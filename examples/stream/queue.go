// Package stream은 제품 Hyperliquid 수신 큐의 생산자·소비자, 큐 포화 시 연결 세대 전환,
// 이전 연결 세대 이벤트 폐기를 표준 라이브러리만으로 보여 주는 교육용 축소 모델이다.
// 실제 WebSocket 연결, 구독·ACK, ping, 재연결 대기, 운영 설정은 들어 있지 않다.
package stream

import (
	"context"
	"encoding/json"
	"sync"
)

const wsMaxInboundMessages = 2000

type wsEvent struct {
	generation int64
	channel    string
	data       json.RawMessage
}

// 발췌: 아래 wsQueue·newWSQueue·push·pop·clear는 제품 internal/hyperliquid/ws.go의
// 수신 큐 핵심을 국소 발췌한 것이다. 제품의 연결·구독 처리 코드는 뺐다.
type wsQueue struct {
	mu    sync.Mutex
	items []wsEvent
	wake  chan struct{}
}

func newWSQueue() *wsQueue {
	return &wsQueue{wake: make(chan struct{}, 1)}
}

func (q *wsQueue) push(event wsEvent) bool {
	q.mu.Lock()
	if len(q.items) >= wsMaxInboundMessages {
		q.mu.Unlock()
		return false
	}
	q.items = append(q.items, event)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return true
}

func (q *wsQueue) pop(ctx context.Context) (wsEvent, bool) {
	for {
		if ctx.Err() != nil {
			return wsEvent{}, false
		}
		q.mu.Lock()
		if len(q.items) > 0 {
			event := q.items[0]
			copy(q.items, q.items[1:])
			q.items = q.items[:len(q.items)-1]
			q.mu.Unlock()
			return event, true
		}
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			return wsEvent{}, false
		case <-q.wake:
		}
	}
}

func (q *wsQueue) clear() {
	q.mu.Lock()
	q.items = nil
	q.mu.Unlock()
}

// 축소 모델: 제품 runSession의 연결 세대 상태와 검사 규칙(setActive·clearActive·isActive·
// nextGeneration)만 남겼다. 실제 서빙 루프와 소켓 재연결·구독 ACK 검증은 제외했다.
type runSession struct {
	queue *wsQueue

	stateMu   sync.Mutex
	activeGen int64
	lastGen   int64
}

func newRunSession() *runSession {
	return &runSession{queue: newWSQueue()}
}

func (s *runSession) setActive(generation int64) {
	s.stateMu.Lock()
	s.activeGen = generation
	s.stateMu.Unlock()
	s.queue.clear()
}

func (s *runSession) clearActive(generation int64) {
	s.stateMu.Lock()
	if s.activeGen == generation {
		s.activeGen = 0
	}
	s.stateMu.Unlock()
	s.queue.clear()
}

func (s *runSession) isActive(generation int64) bool {
	s.stateMu.Lock()
	active := generation != 0 && s.activeGen == generation
	s.stateMu.Unlock()
	return active
}

func (s *runSession) nextGeneration() int64 {
	s.stateMu.Lock()
	s.lastGen++
	generation := s.lastGen
	s.stateMu.Unlock()
	return generation
}

// 축소 모델: 제품 Run의 수신 처리 루프처럼 pop한 뒤 현재 연결 세대인지 확인해
// 이전 세대 이벤트를 버린다. 콜백 오류 시 큐를 비우고 종료하는 규칙만 남겼다.
func (s *runSession) dispatch(ctx context.Context, onEvent func(wsEvent) error) error {
	for {
		event, ok := s.queue.pop(ctx)
		if !ok {
			return nil
		}
		if !s.isActive(event.generation) {
			continue
		}
		if onEvent != nil {
			if err := onEvent(event); err != nil {
				s.queue.clear()
				return err
			}
		}
	}
}
