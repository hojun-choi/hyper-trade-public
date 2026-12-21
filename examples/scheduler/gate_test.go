package scheduler

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"
)

type acquireResult struct {
	permit *gatePermit
	err    error
}

type fakeGateTimer struct {
	clock   *fakeGateClock
	id      int
	at      int64
	fn      func()
	stopped bool
}

func (t *fakeGateTimer) Stop() {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	if t.stopped {
		return
	}
	t.stopped = true
	for index, timer := range t.clock.timers {
		if timer == t {
			t.clock.timers = append(t.clock.timers[:index], t.clock.timers[index+1:]...)
			return
		}
	}
}

type fakeGateClock struct {
	mu     sync.Mutex
	now    int64
	nextID int
	timers []*fakeGateTimer
}

func newFakeGateClock() *fakeGateClock {
	return &fakeGateClock{}
}

func (c *fakeGateClock) nowMs() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeGateClock) setTimer(delayMs int64, fn func()) gateTimer {
	if delayMs < 0 {
		delayMs = 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextID++
	timer := &fakeGateTimer{
		clock: c,
		id:    c.nextID,
		at:    c.now + delayMs,
		fn:    fn,
	}
	c.timers = append(c.timers, timer)
	return timer
}

func (c *fakeGateClock) advance(ms int64) {
	c.mu.Lock()
	c.now += ms
	c.mu.Unlock()
	for guard := 0; guard < 1000; guard++ {
		c.mu.Lock()
		var due *fakeGateTimer
		for _, timer := range c.timers {
			if timer.stopped || timer.at > c.now {
				continue
			}
			if due == nil || timer.at < due.at || (timer.at == due.at && timer.id < due.id) {
				due = timer
			}
		}
		if due == nil {
			c.mu.Unlock()
			break
		}
		due.stopped = true
		for index, timer := range c.timers {
			if timer == due {
				c.timers = append(c.timers[:index], c.timers[index+1:]...)
				break
			}
		}
		c.mu.Unlock()
		due.fn()
	}
}

func newFakeGate(t *testing.T, options gateOptions) (*restAdmissionGate, *fakeGateClock) {
	t.Helper()
	clock := newFakeGateClock()
	options.nowMs = clock.nowMs
	options.setTimer = clock.setTimer
	return newRestAdmissionGate(options), clock
}

func waitForGate(t *testing.T, predicate func() bool, label string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if predicate() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("시간 초과: %s", label)
}

func commitAndSettle(t *testing.T, gate *restAdmissionGate, lane gateLane, weight, actual int, definitive bool) {
	t.Helper()
	permit, _, err := gate.acquire(context.Background(), lane, weight)
	if err != nil {
		t.Fatalf("acquire 실패: %v", err)
	}
	if result := gate.commit(permit); !result.ok {
		t.Fatalf("commit 실패: %+v", result)
	}
	if !gate.settle(permit, actual, definitive) {
		t.Fatal("settle가 거절되었습니다")
	}
}

func waitAcquireResult(t *testing.T, channel <-chan acquireResult, label string) acquireResult {
	t.Helper()
	select {
	case result := <-channel:
		return result
	case <-time.After(2 * time.Second):
		t.Fatalf("%s 시간 초과", label)
		return acquireResult{}
	}
}

func TestBudgetsAndLanes(t *testing.T) {
	gate, _ := newFakeGate(t, gateOptions{})
	for index := 0; index < 480; index++ {
		commitAndSettle(t, gate, gateLaneGeneral, 2, 2, true)
	}
	snapshot := gate.snapshot()
	if snapshot.usedGeneralWeight != 960 || snapshot.usedGlobalWeight != 960 {
		t.Fatalf("일반 960 경계 불일치: %+v", snapshot)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, _, err := gate.acquire(ctx, gateLaneGeneral, 2); !errors.Is(err, errAborted) {
		t.Fatalf("일반 예산 초과 대기는 취소되어야 합니다: %v", err)
	}
	if snapshot = gate.snapshot(); snapshot.waitingGeneral != 0 || snapshot.reservedGlobalWeight != 0 {
		t.Fatalf("취소 뒤 대기·예약이 남았습니다: %+v", snapshot)
	}

	commitAndSettle(t, gate, gateLanePriority, 2, 2, true)
	snapshot = gate.snapshot()
	if snapshot.usedGeneralWeight != 960 || snapshot.usedGlobalWeight != 962 {
		t.Fatalf("우선 레인 전역 보충 불일치: %+v", snapshot)
	}

	for index := 0; index < 119; index++ {
		commitAndSettle(t, gate, gateLanePriority, 2, 2, true)
	}
	snapshot = gate.snapshot()
	if snapshot.usedGlobalWeight != 1200 {
		t.Fatalf("전역 1,200 경계 불일치: %+v", snapshot)
	}

	priorityCtx, priorityCancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer priorityCancel()
	if _, _, err := gate.acquire(priorityCtx, gateLanePriority, 2); !errors.Is(err, errAborted) {
		t.Fatalf("전역 예산 초과 우선 대기도 취소되어야 합니다: %v", err)
	}
	if snapshot = gate.snapshot(); snapshot.lastWaitReason != "GLOBAL_BUDGET" {
		t.Fatalf("전역 예산 대기 사유 불일치: %+v", snapshot)
	}
}

func TestReservationSettlementAndWindowExpiry(t *testing.T) {
	gate, clock := newFakeGate(t, gateOptions{})
	permit, waitedMs, err := gate.acquire(context.Background(), gateLaneGeneral, 120)
	if err != nil || permit == nil || waitedMs != 0 {
		t.Fatalf("즉시 허가 불일치: permit=%+v waited=%d err=%v", permit, waitedMs, err)
	}
	snapshot := gate.snapshot()
	if snapshot.reservedGlobalWeight != 120 || snapshot.reservedGeneralWeight != 120 {
		t.Fatalf("전송 전 예약 불일치: %+v", snapshot)
	}

	if result := gate.commit(permit); !result.ok {
		t.Fatalf("commit 실패: %+v", result)
	}
	if snapshot = gate.snapshot(); snapshot.reservedGlobalWeight != 120 {
		t.Fatalf("commit 뒤에도 정산 전 예약이 유지되어야 합니다: %+v", snapshot)
	}
	if !gate.settle(permit, 20, true) {
		t.Fatal("확정 정산이 거절되었습니다")
	}
	snapshot = gate.snapshot()
	if snapshot.usedGlobalWeight != 20 || snapshot.usedGeneralWeight != 20 ||
		snapshot.reservedGlobalWeight != 0 || snapshot.unknownSettledCount != 0 {
		t.Fatalf("확정 정산 불일치: %+v", snapshot)
	}
	if gate.settle(permit, 20, true) || gate.release(permit) {
		t.Fatal("이미 정산된 permit은 다시 정산·회수되면 안 됩니다")
	}

	unstarted, _, err := gate.acquire(context.Background(), gateLaneGeneral, 120)
	if err != nil {
		t.Fatalf("미전송 예약 acquire 실패: %v", err)
	}
	if !gate.release(unstarted) {
		t.Fatal("미전송 permit 회수가 실패했습니다")
	}
	if gate.release(unstarted) {
		t.Fatal("같은 permit은 두 번 회수되면 안 됩니다")
	}
	if snapshot = gate.snapshot(); snapshot.reservedGlobalWeight != 0 {
		t.Fatalf("회수 뒤 예약이 남았습니다: %+v", snapshot)
	}

	unknown, _, err := gate.acquire(context.Background(), gateLaneGeneral, 120)
	if err != nil {
		t.Fatalf("미상 정산 acquire 실패: %v", err)
	}
	if result := gate.commit(unknown); !result.ok {
		t.Fatalf("미상 정산 commit 실패: %+v", result)
	}
	if !gate.settle(unknown, 120, false) {
		t.Fatal("미상 정산이 거절되었습니다")
	}
	snapshot = gate.snapshot()
	if snapshot.usedGlobalWeight != 140 || snapshot.unknownSettledCount != 1 || snapshot.unknownSettledWeight != 120 {
		t.Fatalf("미상 정산 불일치: %+v", snapshot)
	}
	clock.advance(restWindowMs)
	snapshot = gate.snapshot()
	if snapshot.usedGlobalWeight != 0 || snapshot.unknownSettledCount != 0 || snapshot.unknownSettledWeight != 0 {
		t.Fatalf("창 만료 뒤 원장이 남았습니다: %+v", snapshot)
	}
}

func TestPriorityAndSameLaneFIFO(t *testing.T) {
	gate, clock := newFakeGate(t, gateOptions{})
	for index := 0; index < 430; index++ {
		commitAndSettle(t, gate, gateLaneGeneral, 2, 2, true)
	}

	historyCh := make(chan acquireResult, 1)
	go func() {
		permit, _, err := gate.acquire(context.Background(), gateLaneGeneral, 120)
		historyCh <- acquireResult{permit: permit, err: err}
	}()
	waitForGate(t, func() bool { return gate.snapshot().waitingGeneral == 1 }, "일반 첫 대기")

	positionCh := make(chan acquireResult, 1)
	go func() {
		permit, _, err := gate.acquire(context.Background(), gateLaneGeneral, 2)
		positionCh <- acquireResult{permit: permit, err: err}
	}()
	waitForGate(t, func() bool { return gate.snapshot().waitingGeneral == 2 }, "일반 두 번째 대기")
	if snapshot := gate.snapshot(); snapshot.lastWaitReason != "GENERAL_BUDGET" {
		t.Fatalf("대기 사유 불일치: %+v", snapshot)
	}

	priorityPermit, _, err := gate.acquire(context.Background(), gateLanePriority, 2)
	if err != nil {
		t.Fatalf("우선 레인은 일반 대기와 별개로 즉시 허가되어야 합니다: %v", err)
	}
	if result := gate.commit(priorityPermit); !result.ok {
		t.Fatalf("우선 레인 commit 실패: %+v", result)
	}
	if !gate.settle(priorityPermit, 2, true) {
		t.Fatal("우선 레인 settle 실패")
	}
	if snapshot := gate.snapshot(); snapshot.waitingGeneral != 2 {
		t.Fatalf("우선 요청 뒤 일반 대기 수가 바뀌었습니다: %+v", snapshot)
	}

	clock.advance(restWindowMs)
	history := waitAcquireResult(t, historyCh, "이력 대기 재개")
	position := waitAcquireResult(t, positionCh, "포지션 대기 재개")
	if history.err != nil || history.permit == nil || position.err != nil || position.permit == nil {
		t.Fatalf("일반 대기 재개 실패: history=%+v position=%+v", history, position)
	}
	if history.permit.id >= position.permit.id {
		t.Fatalf("같은 레인 FIFO 순서가 뒤집혔습니다: history=%d position=%d", history.permit.id, position.permit.id)
	}
	if !gate.release(history.permit) || !gate.release(position.permit) {
		t.Fatal("일반 대기 permit 회수 실패")
	}
	if snapshot := gate.snapshot(); snapshot.waitingGeneral != 0 || snapshot.reservations != 0 {
		t.Fatalf("회수 뒤 대기·예약이 남았습니다: %+v", snapshot)
	}
}

func TestCooldownExtensionAndCommitRace(t *testing.T) {
	gate, clock := newFakeGate(t, gateOptions{})
	applied := gate.noteRateLimit(5000)
	if !applied.extended || applied.remainingMs != 5000 {
		t.Fatalf("초기 429 cooldown 불일치: %+v", applied)
	}
	extended := gate.noteRateLimit(10000)
	if !extended.extended || extended.remainingMs != 10000 {
		t.Fatalf("긴 429 cooldown 연장 불일치: %+v", extended)
	}
	shorter := gate.noteRateLimit(3000)
	if shorter.extended || shorter.remainingMs != 10000 {
		t.Fatalf("짧은 429 cooldown은 연장만 해야 합니다: %+v", shorter)
	}

	waiting := make(chan acquireResult, 1)
	go func() {
		permit, _, err := gate.acquire(context.Background(), gateLaneGeneral, 2)
		waiting <- acquireResult{permit: permit, err: err}
	}()
	waitForGate(t, func() bool {
		snapshot := gate.snapshot()
		return snapshot.waitingGeneral == 1 && snapshot.lastWaitReason == "RATE_LIMIT"
	}, "429 대기")

	clock.advance(9999)
	select {
	case <-waiting:
		t.Fatal("cooldown 종료 전에 허가되면 안 됩니다")
	default:
	}
	clock.advance(1)
	result := waitAcquireResult(t, waiting, "cooldown 해제 뒤 허가")
	if result.err != nil || result.permit == nil {
		t.Fatalf("cooldown 해제 뒤 acquire 실패: %+v", result)
	}
	if !gate.commit(result.permit).ok {
		t.Fatal("cooldown 해제 뒤 commit 실패")
	}
	if !gate.settle(result.permit, 2, true) {
		t.Fatal("cooldown 해제 뒤 settle 실패")
	}
	if snapshot := gate.snapshot(); snapshot.cooldownRemainingMs != 0 {
		t.Fatalf("cooldown이 남았습니다: %+v", snapshot)
	}

	reserved, _, err := gate.acquire(context.Background(), gateLaneGeneral, 2)
	if err != nil {
		t.Fatalf("cooldown 경합용 acquire 실패: %v", err)
	}
	gate.noteRateLimit(1000)
	commit := gate.commit(reserved)
	if commit.ok || commit.reason != "RATE_LIMIT" || commit.blockedBy != "COOLDOWN" {
		t.Fatalf("commit cooldown 재확인 불일치: %+v", commit)
	}
	if !gate.release(reserved) {
		t.Fatal("미전송 permit은 회수되어야 합니다")
	}
	if snapshot := gate.snapshot(); snapshot.reservedGlobalWeight != 0 {
		t.Fatalf("회수 뒤 예약이 남았습니다: %+v", snapshot)
	}
}

func TestRetryWaitsForCooldownAndCommits(t *testing.T) {
	gate, clock := newFakeGate(t, gateOptions{})
	gate.noteRateLimit(1000)

	done := make(chan acquireResult, 1)
	go func() {
		permit, err := gate.acquireCommitted(context.Background(), gateLaneGeneral, 2)
		done <- acquireResult{permit: permit, err: err}
	}()
	waitForGate(t, func() bool { return gate.snapshot().waitingGeneral == 1 }, "cooldown 재시도 대기")

	clock.advance(1000)
	result := waitAcquireResult(t, done, "cooldown 뒤 재시도 허가")
	if result.err != nil || result.permit == nil {
		t.Fatalf("재시도 허가 실패: %+v", result)
	}
	if gate.release(result.permit) {
		t.Fatal("commit된 permit은 release로 회수되면 안 됩니다")
	}
	if !gate.settle(result.permit, 2, true) {
		t.Fatal("재시도 permit 정산 실패")
	}
	if snapshot := gate.snapshot(); snapshot.usedGlobalWeight != 2 || snapshot.reservations != 0 {
		t.Fatalf("재시도 정산 뒤 상태 불일치: %+v", snapshot)
	}
}

func TestCancelPumpsNextWaiter(t *testing.T) {
	gate, _ := newFakeGate(t, gateOptions{generalBudget: 100})
	cancelCtx, cancel := context.WithCancel(context.Background())
	firstDone := make(chan error, 1)
	go func() {
		_, _, err := gate.acquire(cancelCtx, gateLaneGeneral, 200)
		firstDone <- err
	}()
	waitForGate(t, func() bool { return gate.snapshot().waitingGeneral == 1 }, "예산 초과 첫 대기")

	secondDone := make(chan acquireResult, 1)
	go func() {
		permit, _, err := gate.acquire(context.Background(), gateLaneGeneral, 2)
		secondDone <- acquireResult{permit: permit, err: err}
	}()
	waitForGate(t, func() bool { return gate.snapshot().waitingGeneral == 2 }, "같은 레인 두 번째 대기")

	cancel()
	select {
	case err := <-firstDone:
		if !errors.Is(err, errAborted) {
			t.Fatalf("첫 대기 취소 오류 불일치: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("첫 대기 취소 시간 초과")
	}
	select {
	case result := <-secondDone:
		if result.err != nil || result.permit == nil {
			t.Fatalf("앞 대기 취소 뒤 다음 작업이 허가되어야 합니다: %+v", result)
		}
		if !gate.release(result.permit) {
			t.Fatal("두 번째 permit 회수 실패")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("앞 대기 취소 뒤 다음 작업 허가 시간 초과")
	}
	if snapshot := gate.snapshot(); snapshot.waitingGeneral != 0 || snapshot.reservedGlobalWeight != 0 {
		t.Fatalf("취소 처리 뒤 대기·예약이 남았습니다: %+v", snapshot)
	}
}

func TestConcurrentReserveAndSettle(t *testing.T) {
	gate, _ := newFakeGate(t, gateOptions{})
	const workers = 8
	const rounds = 10
	const weight = 10

	errCh := make(chan error, workers)
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for round := 0; round < rounds; round++ {
				permit, _, err := gate.acquire(context.Background(), gateLaneGeneral, weight)
				if err != nil {
					errCh <- err
					return
				}
				if result := gate.commit(permit); !result.ok {
					errCh <- errCommitDenied
					return
				}
				if !gate.settle(permit, weight, true) {
					errCh <- errCommitDenied
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("동시 예약·정산 실패: %v", err)
	}
	snapshot := gate.snapshot()
	if snapshot.usedGlobalWeight != workers*rounds*weight ||
		snapshot.usedGeneralWeight != workers*rounds*weight ||
		snapshot.reservations != 0 || snapshot.waitingGeneral != 0 || snapshot.waitingPriority != 0 {
		t.Fatalf("동시 처리 뒤 원장 불일치: %+v", snapshot)
	}
}

func TestParseRetryAfterMs(t *testing.T) {
	receivedAt := time.Date(2026, time.November, 21, 6, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		header string
		at     time.Time
		wantMs int64
		want   string
		valid  bool
	}{
		{"초 유효", "7", receivedAt, 7000, "SECONDS", true},
		{"0 폴백", "0", receivedAt, 0, "FALLBACK", false},
		{"음수 폴백", "-3", receivedAt, 0, "FALLBACK", false},
		{"빈 값", "", receivedAt, 0, "FALLBACK", false},
		{"임의 문자열", "not-a-date", receivedAt, 0, "FALLBACK", false},
		{"미래 HTTP-date", receivedAt.Add(30 * time.Second).Format(http.TimeFormat), receivedAt, 30000, "HTTP_DATE", true},
		{"과거 HTTP-date", receivedAt.Add(-30 * time.Second).Format(http.TimeFormat), receivedAt, 0, "FALLBACK", false},
		{"RFC850", receivedAt.Add(30 * time.Second).Format(time.RFC850), receivedAt, 30000, "HTTP_DATE", true},
		{"asctime", receivedAt.Add(30 * time.Second).Format(time.ANSIC), receivedAt, 30000, "HTTP_DATE", true},
		{"ISO 거절", "2026-11-21T06:05:00Z", receivedAt, 0, "FALLBACK", false},
		{"부호 초 거절", "+5", receivedAt, 0, "FALLBACK", false},
		{"소수 초 거절", "1.5", receivedAt, 0, "FALLBACK", false},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			got := parseRetryAfterMs(item.header, item.at)
			if got.source != item.want || got.hasValue != item.valid || got.retryAfterMs != item.wantMs {
				t.Fatalf("parseRetryAfterMs(%q) = %+v, want ms=%d source=%s valid=%v", item.header, got, item.wantMs, item.want, item.valid)
			}
		})
	}
}
