package trigger

import "testing"

func TestEventTriggers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		event Event
		want  bool
	}{
		{"진입 체결", Event{Kind: KindFill, Qty: 10}, true},
		{"감축 체결", Event{Kind: KindFill, Qty: -3}, true},
		{"0 체결", Event{Kind: KindFill, Qty: 0}, false},
		{"정상 반환", Event{Kind: KindReturnNormal, Qty: 4}, true},
		{"정상 반환 음수", Event{Kind: KindReturnNormal, Qty: -4}, true},
		{"0 정상 반환", Event{Kind: KindReturnNormal, Qty: 0}, false},
		{"REST 확정 0 반환", Event{Kind: KindRestConfirm, Qty: 0}, true},
		{"REST 확정 유효 반환", Event{Kind: KindRestConfirm, Qty: 4}, true},
		{"오류 반환", Event{Kind: KindReturnError, Qty: 4}, false},
		{"보정", Event{Kind: KindAdjust, Qty: 10}, false},
		{"미전송 복원", Event{Kind: KindRestore, Qty: 7}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.event.Triggers(); got != tc.want {
				t.Fatalf("Triggers()=%v, want %v", got, tc.want)
			}
		})
	}
}

func TestLanePendingAndTrigger(t *testing.T) {
	var l lane
	if l.pending() {
		t.Fatal("빈 레인은 대기 신호가 없어야 합니다")
	}
	l.trigger(1000)
	if !l.pending() || l.triggerMS != 1000 || l.triggerSeq != 1 {
		t.Fatalf("첫 트리거 상태=(pending=%v, ms=%d, seq=%d)", l.pending(), l.triggerMS, l.triggerSeq)
	}
	l.trigger(900)
	if l.triggerMS != 1000 || l.triggerSeq != 2 {
		t.Fatalf("이전 시각 트리거가 최신 시각을 덮었습니다: ms=%d seq=%d", l.triggerMS, l.triggerSeq)
	}
	l.trigger(1200)
	if l.triggerMS != 1200 || l.triggerSeq != 3 {
		t.Fatalf("새 시각 트리거 상태=(ms=%d seq=%d)", l.triggerMS, l.triggerSeq)
	}
	l.handledSeq = l.triggerSeq
	if l.pending() {
		t.Fatal("처리 뒤 대기 신호가 남았습니다")
	}
	l.trigger(500)
	if !l.pending() || l.triggerMS != 500 || l.triggerSeq != 4 {
		t.Fatalf("처리 후 새 트리거 상태=(pending=%v, ms=%d, seq=%d)", l.pending(), l.triggerMS, l.triggerSeq)
	}
}

func TestRecentTriggerBoundary(t *testing.T) {
	for _, tc := range []struct {
		name       string
		endMS      int64
		receivedMS int64
		want       bool
	}{
		{"같은 시각", 5000, 5000, true},
		{"정확히 1000ms", 5000, 4000, true},
		{"1001ms 이전", 5000, 3999, false},
		{"미래 수신", 5000, 5001, false},
		{"수신 시각 없음", 5000, 0, false},
		{"음수 수신 시각", 5000, -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := recentTrigger(tc.endMS, tc.receivedMS); got != tc.want {
				t.Fatalf("recentTrigger(%d, %d)=%v, want %v", tc.endMS, tc.receivedMS, got, tc.want)
			}
		})
	}
}

func TestEndsCycle(t *testing.T) {
	for _, tc := range []struct {
		name     string
		flat     bool
		before   int64
		signed   int64
		wantTrue bool
	}{
		{"실제 청산", true, 10, 0, true},
		{"+10 뒤 -10 반전", false, 10, -10, true},
		{"+10 뒤 -13 반전", false, 10, -13, true},
		{"-10 뒤 +3 반전", false, -10, 3, true},
		{"같은 방향 증가", false, 10, 4, false},
		{"보유 0에서 진입", false, 0, 5, false},
		{"부호 없는 0", false, 10, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := endsCycle(tc.flat, tc.before, tc.signed); got != tc.wantTrue {
				t.Fatalf("endsCycle(%v, %d, %d)=%v, want %v", tc.flat, tc.before, tc.signed, got, tc.wantTrue)
			}
		})
	}
}

func TestLaneSignedResidualAndAccrueOnly(t *testing.T) {
	var l lane
	l.receive(Event{Kind: KindFill, Qty: 10, AtMS: 1000})
	if l.residual != 10 || l.triggerSeq != 1 || !l.pending() {
		t.Fatalf("+10 체결 상태=(residual=%d seq=%d pending=%v)", l.residual, l.triggerSeq, l.pending())
	}
	l.receive(Event{Kind: KindAdjust, Qty: -2, AtMS: 1100})
	l.receive(Event{Kind: KindReturnError, Qty: 1, AtMS: 1200})
	l.receive(Event{Kind: KindRestore, Qty: 1, AtMS: 1300})
	if l.residual != 10 || l.triggerSeq != 1 {
		t.Fatalf("적립 전용 사건이 신호를 만들었습니다: residual=%d seq=%d", l.residual, l.triggerSeq)
	}

	l.receive(Event{Kind: KindFill, Qty: -10, AtMS: 2000})
	if l.residual != 0 || l.triggerSeq != 2 {
		t.Fatalf("+10 뒤 -10 상태=(residual=%d seq=%d)", l.residual, l.triggerSeq)
	}
	l.receive(Event{Kind: KindFill, Qty: -3, AtMS: 3000})
	if l.residual != -3 || l.triggerSeq != 3 {
		t.Fatalf("추가 -3 뒤 상태=(residual=%d seq=%d)", l.residual, l.triggerSeq)
	}

	var other lane
	other.receive(Event{Kind: KindFill, Qty: 10, AtMS: 1000})
	other.receive(Event{Kind: KindFill, Qty: -13, AtMS: 2000})
	if other.residual != -3 || other.triggerSeq != 2 {
		t.Fatalf("+10 뒤 -13 상태=(residual=%d seq=%d)", other.residual, other.triggerSeq)
	}

	var adjustThenFill lane
	adjustThenFill.receive(Event{Kind: KindAdjust, Qty: 10, AtMS: 1000})
	if adjustThenFill.residual != 10 || adjustThenFill.pending() {
		t.Fatalf("ADJUST 단독 상태=(residual=%d pending=%v)", adjustThenFill.residual, adjustThenFill.pending())
	}
	adjustThenFill.receive(Event{Kind: KindFill, Qty: -3, AtMS: 1100})
	if adjustThenFill.residual != 7 || !adjustThenFill.pending() || adjustThenFill.triggerSeq != 1 {
		t.Fatalf("ADJUST 뒤 FILL 상태=(residual=%d pending=%v seq=%d)", adjustThenFill.residual, adjustThenFill.pending(), adjustThenFill.triggerSeq)
	}
}

func TestLaneReturnTriggerBoundary(t *testing.T) {
	var l lane
	l.receive(Event{Kind: KindReturnError, Qty: 4, AtMS: 1000})
	l.receive(Event{Kind: KindReturnNormal, Qty: 0, AtMS: 1100})
	if l.pending() || l.residual != 4 {
		t.Fatalf("정상 0 반환·오류 반환 상태=(pending=%v residual=%d)", l.pending(), l.residual)
	}
	l.receive(Event{Kind: KindReturnNormal, Qty: 3, AtMS: 1200})
	if !l.pending() || l.triggerSeq != 1 || l.residual != 7 {
		t.Fatalf("정상 반환 트리거 상태=(pending=%v seq=%d residual=%d)", l.pending(), l.triggerSeq, l.residual)
	}
	l.receive(Event{Kind: KindReturnError, Qty: -2, AtMS: 1300})
	if l.triggerSeq != 1 || l.residual != 5 {
		t.Fatalf("추가 오류 반환이 신호를 만들었습니다: seq=%d residual=%d", l.triggerSeq, l.residual)
	}
}
