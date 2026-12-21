package stream

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestQueuePushPopPreservesOrderAndWaitsForCancel(t *testing.T) {
	queue := newWSQueue()
	want := []string{`{"n":1}`, `{"n":2}`, `{"n":3}`}
	for index, payload := range want {
		event := wsEvent{
			generation: 1,
			channel:    "trades",
			data:       []byte(payload),
		}
		if !queue.push(event) {
			t.Fatalf("%d번째 이벤트 push가 거절되었습니다", index)
		}
	}

	for index, payload := range want {
		event, ok := queue.pop(context.Background())
		if !ok {
			t.Fatalf("%d번째 이벤트 pop이 실패했습니다", index)
		}
		if event.generation != 1 || event.channel != "trades" || string(event.data) != payload {
			t.Fatalf("%d번째 이벤트 불일치: %+v", index, event)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if event, ok := queue.pop(ctx); ok {
		t.Fatalf("빈 큐에서 이벤트가 반환되었습니다: %+v", event)
	}
}

func TestQueueSaturationRejectsAndClearRecovers(t *testing.T) {
	queue := newWSQueue()
	for index := 0; index < wsMaxInboundMessages; index++ {
		event := wsEvent{
			generation: 1,
			channel:    "trades",
			data:       []byte(fmt.Sprintf(`{"seq":%d}`, index)),
		}
		if !queue.push(event) {
			t.Fatalf("한도 이내 %d번째 이벤트가 거절되었습니다", index)
		}
	}
	if queue.push(wsEvent{generation: 1, channel: "trades", data: []byte(`{"seq":2000}`)}) {
		t.Fatal("한도 초과 이벤트가 허용되었습니다")
	}

	for index := 0; index < wsMaxInboundMessages; index++ {
		event, ok := queue.pop(context.Background())
		if !ok {
			t.Fatalf("기존 %d번째 이벤트가 사라졌습니다", index)
		}
		if string(event.data) != fmt.Sprintf(`{"seq":%d}`, index) {
			t.Fatalf("기존 이벤트 순서 불일치: %s", event.data)
		}
	}

	queue.clear()
	if !queue.push(wsEvent{generation: 1, channel: "trades", data: []byte(`{"seq":"after-clear"}`)}) {
		t.Fatal("초기화 뒤 push가 거절되었습니다")
	}
	event, ok := queue.pop(context.Background())
	if !ok || string(event.data) != `{"seq":"after-clear"}` {
		t.Fatalf("초기화 뒤 이벤트 불일치: ok=%v event=%+v", ok, event)
	}
}

func TestGenerationInvalidatesOldQueuedAndLateEvents(t *testing.T) {
	session := newRunSession()
	first := session.nextGeneration()
	session.setActive(first)
	if !session.queue.push(wsEvent{generation: first, channel: "trades", data: []byte("old-before-reconnect")}) {
		t.Fatal("첫 세대 이벤트 push 실패")
	}

	second := session.nextGeneration()
	session.setActive(second)
	session.queue.mu.Lock()
	queuedAfterSwitch := len(session.queue.items)
	session.queue.mu.Unlock()
	if queuedAfterSwitch != 0 {
		t.Fatalf("세대 전환 뒤 이전 큐가 비워지지 않았습니다: %d", queuedAfterSwitch)
	}

	// 이전 세대 생산자가 늦게 넣은 이벤트와 현재 세대 이벤트를 함께 둔다.
	if !session.queue.push(wsEvent{generation: first, channel: "trades", data: []byte("old-late")}) {
		t.Fatal("지연된 이전 세대 이벤트 push 실패")
	}
	if !session.queue.push(wsEvent{generation: second, channel: "trades", data: []byte("new")}) {
		t.Fatal("현재 세대 이벤트 push 실패")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var delivered []string
	err := session.dispatch(ctx, func(event wsEvent) error {
		delivered = append(delivered, string(event.data))
		cancel()
		return nil
	})
	if err != nil {
		t.Fatalf("dispatch 오류: %v", err)
	}
	if len(delivered) != 1 || delivered[0] != "new" {
		t.Fatalf("현재 세대 이벤트만 전달되어야 합니다: %v", delivered)
	}
}

func TestSaturationTriggersConnectionGenerationRecovery(t *testing.T) {
	session := newRunSession()
	first := session.nextGeneration()
	session.setActive(first)
	for index := 0; index < wsMaxInboundMessages; index++ {
		if !session.queue.push(wsEvent{generation: first, channel: "trades", data: []byte("old")}) {
			t.Fatalf("한도 이내 %d번째 이벤트 push 실패", index)
		}
	}
	if session.queue.push(wsEvent{generation: first, channel: "trades", data: []byte("overflow")}) {
		t.Fatal("포화 큐가 초과 이벤트를 허용했습니다")
	}

	// 제품 readLoop가 push 실패를 연결 종료로 돌리고, connectionLoop가 다음 세대로
	// 다시 연결하는 흐름만 남긴 축소 모델이다.
	session.clearActive(first)
	second := session.nextGeneration()
	session.setActive(second)
	session.queue.mu.Lock()
	queuedAfterReconnect := len(session.queue.items)
	session.queue.mu.Unlock()
	if queuedAfterReconnect != 0 {
		t.Fatalf("재연결 전환 뒤 이전 큐가 남았습니다: %d", queuedAfterReconnect)
	}
	if session.isActive(first) || !session.isActive(second) {
		t.Fatal("연결 세대 활성 상태가 전환되지 않았습니다")
	}

	if !session.queue.push(wsEvent{generation: first, channel: "trades", data: []byte("stale")}) {
		t.Fatal("이전 세대 잔여 이벤트 push 실패")
	}
	if !session.queue.push(wsEvent{generation: second, channel: "trades", data: []byte("recovered")}) {
		t.Fatal("새 세대 이벤트 push 실패")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var delivered []string
	err := session.dispatch(ctx, func(event wsEvent) error {
		delivered = append(delivered, string(event.data))
		cancel()
		return nil
	})
	if err != nil {
		t.Fatalf("복구 dispatch 오류: %v", err)
	}
	if len(delivered) != 1 || delivered[0] != "recovered" {
		t.Fatalf("복구 뒤 새 세대 이벤트만 전달되어야 합니다: %v", delivered)
	}
}

func TestProducerConsumerConcurrentPreservesPerProducerOrder(t *testing.T) {
	session := newRunSession()
	generation := session.nextGeneration()
	session.setActive(generation)

	const producers = 4
	const eventsPerProducer = 200
	const total = producers * eventsPerProducer
	if total >= wsMaxInboundMessages {
		t.Fatalf("시험 입력이 큐 한도를 넘습니다: %d", total)
	}

	var producerWG sync.WaitGroup
	rejected := make(chan string, producers*eventsPerProducer)
	for producer := 0; producer < producers; producer++ {
		producerWG.Add(1)
		go func(producer int) {
			defer producerWG.Done()
			for sequence := 0; sequence < eventsPerProducer; sequence++ {
				payload := []byte(fmt.Sprintf("%d:%d", producer, sequence))
				if !session.queue.push(wsEvent{generation: generation, channel: "trades", data: payload}) {
					rejected <- string(payload)
					return
				}
			}
		}(producer)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	delivered := make([]string, 0, total)
	lastSequence := map[int]int{}
	err := session.dispatch(ctx, func(event wsEvent) error {
		var producer, sequence int
		if _, err := fmt.Sscanf(string(event.data), "%d:%d", &producer, &sequence); err != nil {
			return err
		}
		if previous, exists := lastSequence[producer]; exists && sequence != previous+1 {
			return fmt.Errorf("생산자 %d 순서 불일치: %d 뒤에 %d", producer, previous, sequence)
		}
		lastSequence[producer] = sequence
		delivered = append(delivered, string(event.data))
		if len(delivered) == total {
			cancel()
		}
		return nil
	})

	producerWG.Wait()
	close(rejected)
	for payload := range rejected {
		t.Fatalf("한도 이내인데 push가 거절되었습니다: %s", payload)
	}
	if err != nil {
		t.Fatalf("소비자 dispatch 오류: %v", err)
	}
	if len(delivered) != total {
		t.Fatalf("전달 수 불일치: got=%d want=%d", len(delivered), total)
	}
	if len(lastSequence) != producers {
		t.Fatalf("모든 생산자 이벤트가 전달되지 않았습니다: %d", len(lastSequence))
	}
}
