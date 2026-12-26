package trigger

import "testing"

func TestBusySentSuccessFollowsReduction(t *testing.T) {
	d := NewDispatcher()
	if !d.Receive(Event{Kind: KindFill, Qty: 10, AtMS: 1000}) {
		t.Fatal("첫 +10 체결이 계산을 시작하지 않았습니다")
	}
	if !d.Busy() || d.Reserved() != 10 || d.Residual() != 0 {
		t.Fatalf("시작 상태=(busy=%v reserved=%d residual=%d)", d.Busy(), d.Reserved(), d.Residual())
	}
	if d.Receive(Event{Kind: KindFill, Qty: -3, AtMS: 1100}) {
		t.Fatal("계산 중 사건이 다음 계산을 즉시 시작했습니다")
	}
	if d.Residual() != -3 || !d.Pending() {
		t.Fatalf("계산 중 적립 상태=(residual=%d pending=%v)", d.Residual(), d.Pending())
	}
	if !d.Complete(true, 1200) {
		t.Fatal("송신 성공 뒤 -3 후속 판단이 시작되지 않았습니다")
	}
	if !d.Busy() || d.Reserved() != -3 || d.Residual() != 0 {
		t.Fatalf("후속 상태=(busy=%v reserved=%d residual=%d)", d.Busy(), d.Reserved(), d.Residual())
	}
	if d.Complete(true, 1300) {
		t.Fatal("새 신호 없이 추가 계산이 시작되었습니다")
	}
	if d.Busy() || d.Pending() || d.Residual() != 0 {
		t.Fatalf("종료 상태=(busy=%v pending=%v residual=%d)", d.Busy(), d.Pending(), d.Residual())
	}
}

func TestBusyUnsentRestoreCombinesToSeven(t *testing.T) {
	d := NewDispatcher()
	if !d.Receive(Event{Kind: KindFill, Qty: 10, AtMS: 1000}) {
		t.Fatal("첫 +10 체결이 계산을 시작하지 않았습니다")
	}
	d.Receive(Event{Kind: KindFill, Qty: -3, AtMS: 1100})
	if !d.Complete(false, 1200) {
		t.Fatal("미전송 복원 뒤 -3 신호의 후속 판단이 시작되지 않았습니다")
	}
	if !d.Busy() || d.Reserved() != 7 || d.Residual() != 0 {
		t.Fatalf("미전송 복원 후속 상태=(busy=%v reserved=%d residual=%d)", d.Busy(), d.Reserved(), d.Residual())
	}
}

func TestUnsentRestoreWithoutNewTriggerAccruesOnly(t *testing.T) {
	d := NewDispatcher()
	if !d.Receive(Event{Kind: KindFill, Qty: 10, AtMS: 1000}) {
		t.Fatal("첫 +10 체결이 계산을 시작하지 않았습니다")
	}
	if d.Complete(false, 1100) {
		t.Fatal("새 신호 없이 미전송 복원이 계산을 시작했습니다")
	}
	if d.Busy() || d.Pending() || d.Residual() != 10 || d.Reserved() != 0 {
		t.Fatalf("미전송 복원 직후 상태=(busy=%v pending=%v residual=%d reserved=%d)",
			d.Busy(), d.Pending(), d.Residual(), d.Reserved())
	}
	if d.ResumeRecovery(1200) {
		t.Fatal("복구 확인이 복원 잔량으로 새 계산을 시작했습니다")
	}
	d.Receive(Event{Kind: KindAdjust, Qty: 2, AtMS: 1300})
	if d.Busy() || d.Pending() || d.Residual() != 12 {
		t.Fatalf("복원 뒤 ADJUST 상태=(busy=%v pending=%v residual=%d)", d.Busy(), d.Pending(), d.Residual())
	}
	if !d.Receive(Event{Kind: KindFill, Qty: -5, AtMS: 1400}) {
		t.Fatal("복원 잔량과 새 체결을 합친 계산이 시작되지 않았습니다")
	}
	if d.Reserved() != 7 {
		t.Fatalf("복원 잔량 포함 예약=%d, want 7", d.Reserved())
	}
}

func TestOneNetJudgementAndReductionBeyondEntry(t *testing.T) {
	d := NewDispatcher()
	if !d.Receive(Event{Kind: KindFill, Qty: 10, AtMS: 1000}) {
		t.Fatal("첫 +10 체결이 계산을 시작하지 않았습니다")
	}
	d.Receive(Event{Kind: KindFill, Qty: -10, AtMS: 1100})
	d.Receive(Event{Kind: KindFill, Qty: 4, AtMS: 1200})
	d.Receive(Event{Kind: KindAdjust, Qty: -2, AtMS: 1300})
	if d.Residual() != -8 || !d.Pending() {
		t.Fatalf("다중 적립 상태=(residual=%d pending=%v)", d.Residual(), d.Pending())
	}
	if !d.Complete(true, 1400) {
		t.Fatal("다중 미처리 신호의 후속 판단이 시작되지 않았습니다")
	}
	if d.Reserved() != -8 || d.Residual() != 0 {
		t.Fatalf("순량 판단 예약=%d residual=%d, want -8, 0", d.Reserved(), d.Residual())
	}
	if d.Complete(true, 1500) {
		t.Fatal("한 번의 순량 판단 뒤 추가 계산이 시작되었습니다")
	}

	over := NewDispatcher()
	if !over.Receive(Event{Kind: KindFill, Qty: 10, AtMS: 1000}) {
		t.Fatal("+10 체결이 계산을 시작하지 않았습니다")
	}
	over.Receive(Event{Kind: KindFill, Qty: -13, AtMS: 1100})
	if !over.Complete(true, 1200) {
		t.Fatal("+10 뒤 -13 후속 판단이 시작되지 않았습니다")
	}
	if over.Reserved() != -13 {
		t.Fatalf("+10 뒤 -13 예약=%d, want -13", over.Reserved())
	}
}

func TestRecentWindowBoundaryAndResidualPreservation(t *testing.T) {
	recent := NewDispatcher()
	recent.Receive(Event{Kind: KindFill, Qty: 10, AtMS: 1000})
	recent.Receive(Event{Kind: KindFill, Qty: -3, AtMS: 2000})
	if !recent.Complete(true, 3000) {
		t.Fatal("정확히 1000ms 전 신호가 판단되지 않았습니다")
	}
	if recent.Reserved() != -3 {
		t.Fatalf("1000ms 경계 예약=%d, want -3", recent.Reserved())
	}

	stale := NewDispatcher()
	stale.Receive(Event{Kind: KindFill, Qty: 10, AtMS: 1000})
	stale.Receive(Event{Kind: KindFill, Qty: -3, AtMS: 2000})
	if stale.Complete(true, 3001) {
		t.Fatal("1001ms 전 미처리 신호가 판단되었습니다")
	}
	if stale.Busy() || stale.Pending() || stale.Reserved() != 0 || stale.Residual() != -3 {
		t.Fatalf("보존 상태=(busy=%v pending=%v reserved=%d residual=%d)",
			stale.Busy(), stale.Pending(), stale.Reserved(), stale.Residual())
	}
	if !stale.Receive(Event{Kind: KindFill, Qty: 8, AtMS: 4000}) {
		t.Fatal("보존 잔량 뒤 새 체결이 계산을 시작하지 않았습니다")
	}
	if stale.Reserved() != 5 {
		t.Fatalf("보존 잔량 합산 예약=%d, want 5", stale.Reserved())
	}
}

func TestEndingAndReversalBypassWindow(t *testing.T) {
	for _, tc := range []struct {
		name    string
		qty     int64
		ending  bool
		wantQty int64
	}{
		{"실제 청산", -10, endsCycle(true, 10, -10), -10},
		{"방향 반전", -13, endsCycle(false, 10, -13), -13},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := NewDispatcher()
			if !d.Receive(Event{Kind: KindFill, Qty: 10, AtMS: 1000}) {
				t.Fatal("첫 +10 체결이 계산을 시작하지 않았습니다")
			}
			d.Receive(Event{Kind: KindFill, Qty: tc.qty, AtMS: 2000, EndsCycle: tc.ending})
			if !tc.ending {
				t.Fatal("종료·반전 사건이 종료로 판별되지 않았습니다")
			}
			if !d.Complete(true, 9000) {
				t.Fatal("1000ms를 넘은 종료·반전 신호가 우선 판단되지 않았습니다")
			}
			if d.Reserved() != tc.wantQty {
				t.Fatalf("종료·반전 예약=%d, want %d", d.Reserved(), tc.wantQty)
			}
		})
	}
}

func TestAdjustThenFillStartsOnce(t *testing.T) {
	d := NewDispatcher()
	if d.Receive(Event{Kind: KindAdjust, Qty: 10, AtMS: 1000}) {
		t.Fatal("ADJUST 단독으로 계산이 시작되었습니다")
	}
	if d.Busy() || d.Pending() || d.Residual() != 10 {
		t.Fatalf("ADJUST 단독 상태=(busy=%v pending=%v residual=%d)", d.Busy(), d.Pending(), d.Residual())
	}
	if !d.Receive(Event{Kind: KindFill, Qty: -3, AtMS: 1100}) {
		t.Fatal("ADJUST 뒤 FILL이 계산을 시작하지 않았습니다")
	}
	if d.Reserved() != 7 {
		t.Fatalf("ADJUST 뒤 FILL 예약=%d, want 7", d.Reserved())
	}
}

func TestReturnTriggerRulesThroughDispatcher(t *testing.T) {
	d := NewDispatcher()
	if d.Receive(Event{Kind: KindReturnError, Qty: 4, AtMS: 1000}) {
		t.Fatal("오류 반환이 계산을 시작했습니다")
	}
	if d.Receive(Event{Kind: KindReturnNormal, Qty: 0, AtMS: 1100}) {
		t.Fatal("0 정상 반환이 계산을 시작했습니다")
	}
	if d.Receive(Event{Kind: KindReturnError, Qty: -2, AtMS: 1200}) {
		t.Fatal("두 번째 오류 반환이 계산을 시작했습니다")
	}
	if d.Residual() != 2 || d.Pending() {
		t.Fatalf("반환 적립 상태=(residual=%d pending=%v)", d.Residual(), d.Pending())
	}
	if !d.Receive(Event{Kind: KindReturnNormal, Qty: -1, AtMS: 1300}) {
		t.Fatal("정상 nonzero 반환이 계산을 시작하지 않았습니다")
	}
	if d.Reserved() != 1 {
		t.Fatalf("정상 반환 포함 예약=%d, want 1", d.Reserved())
	}
}

func TestRecoveryIsNotSignalAndDropsStalePending(t *testing.T) {
	d := NewDispatcher()
	d.BeginRecovery()
	if d.Receive(Event{Kind: KindFill, Qty: 10, AtMS: 1000}) {
		t.Fatal("복구 보류 중에 계산이 시작되었습니다")
	}
	if d.Busy() || d.Reserved() != 0 || d.Residual() != 10 || !d.Pending() {
		t.Fatalf("복구 보류 적립 상태=(busy=%v reserved=%d residual=%d pending=%v)",
			d.Busy(), d.Reserved(), d.Residual(), d.Pending())
	}
	if !d.ResumeRecovery(2000) {
		t.Fatal("복구 완료가 직전 1000ms 대기 신호를 이어 가지 않았습니다")
	}
	if !d.Busy() || d.Reserved() != 10 || d.Residual() != 0 {
		t.Fatalf("복구 완료 상태=(busy=%v reserved=%d residual=%d)", d.Busy(), d.Reserved(), d.Residual())
	}

	idle := NewDispatcher()
	idle.BeginRecovery()
	idle.Receive(Event{Kind: KindAdjust, Qty: 5, AtMS: 1000})
	if idle.ResumeRecovery(1100) {
		t.Fatal("복구 완료 자체가 새 신호처럼 계산을 시작했습니다")
	}
	if idle.Busy() || idle.Pending() || idle.Residual() != 5 {
		t.Fatalf("복구 완료 무신호 상태=(busy=%v pending=%v residual=%d)", idle.Busy(), idle.Pending(), idle.Residual())
	}

	stale := NewDispatcher()
	stale.BeginRecovery()
	stale.Receive(Event{Kind: KindFill, Qty: -3, AtMS: 1000})
	if stale.ResumeRecovery(2001) {
		t.Fatal("복구 완료가 1001ms 지난 대기 신호를 판단했습니다")
	}
	if stale.Busy() || stale.Pending() || stale.Reserved() != 0 || stale.Residual() != -3 {
		t.Fatalf("복구 완료 보존 상태=(busy=%v pending=%v reserved=%d residual=%d)",
			stale.Busy(), stale.Pending(), stale.Reserved(), stale.Residual())
	}
	if !stale.Receive(Event{Kind: KindFill, Qty: 2, AtMS: 3000}) {
		t.Fatal("복구 뒤 새 체결이 보존 잔량과 함께 시작되지 않았습니다")
	}
	if stale.Reserved() != -1 {
		t.Fatalf("복구 뒤 보존 잔량 합산 예약=%d, want -1", stale.Reserved())
	}

	ending := NewDispatcher()
	ending.BeginRecovery()
	ending.Receive(Event{Kind: KindFill, Qty: -13, AtMS: 1000, EndsCycle: endsCycle(false, 10, -13)})
	if !ending.ResumeRecovery(9000) {
		t.Fatal("복구 완료 뒤 오래된 종료·반전 신호가 우선 판단되지 않았습니다")
	}
	if ending.Reserved() != -13 {
		t.Fatalf("복구 뒤 종료·반전 예약=%d, want -13", ending.Reserved())
	}
}

func TestEndingSurvivesReturnsAndNextCycleFill(t *testing.T) {
	for _, tc := range []struct {
		name         string
		follow       Event
		wantResidual int64
	}{
		{"오류 반환", Event{Kind: KindReturnError, Qty: 2, AtMS: 2100}, -8},
		{"정상 0 반환", Event{Kind: KindReturnNormal, Qty: 0, AtMS: 2100}, -10},
		{"다른 주기 체결", Event{Kind: KindFill, Qty: 2, AtMS: 2100}, -8},
		{"정상 nonzero 반환", Event{Kind: KindReturnNormal, Qty: 2, AtMS: 2100}, -8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := NewDispatcher()
			if !d.Receive(Event{Kind: KindFill, Qty: 10, AtMS: 1000}) {
				t.Fatal("첫 +10 체결이 계산을 시작하지 않았습니다")
			}
			d.Receive(Event{Kind: KindFill, Qty: -10, AtMS: 2000, EndsCycle: endsCycle(true, 10, -10)})
			if !d.Ending() {
				t.Fatal("종료 사건이 Ending 상태에 기록되지 않았습니다")
			}
			if d.Receive(tc.follow) {
				t.Fatal("계산 중 후속 사건이 다음 계산을 즉시 시작했습니다")
			}
			if !d.Ending() {
				t.Fatal("후속 사건이 기존 종료 판단을 덮었습니다")
			}
			if d.Residual() != tc.wantResidual {
				t.Fatalf("후속 적립 residual=%d, want %d", d.Residual(), tc.wantResidual)
			}
			if !d.Complete(true, 4000) {
				t.Fatal("1001ms를 넘긴 기존 종료 신호가 일반 판단으로 사라졌습니다")
			}
			if !d.Busy() || d.Reserved() != tc.wantResidual || d.Residual() != 0 {
				t.Fatalf("종료 우선 후속 상태=(busy=%v reserved=%d residual=%d)",
					d.Busy(), d.Reserved(), d.Residual())
			}
			if d.Ending() {
				t.Fatal("종료 판단이 시작된 뒤에도 Ending 상태가 남았습니다")
			}
			if d.Complete(true, 4100) {
				t.Fatal("종료 후속 판단 뒤 새 신호 없이 계산이 시작되었습니다")
			}
		})
	}
}

func TestNewFillCombinesResidualImmediatelyAndFollowUpSeparates(t *testing.T) {
	d := NewDispatcher()
	if d.Receive(Event{Kind: KindAdjust, Qty: 7, AtMS: 1000}) {
		t.Fatal("ADJUST 단독으로 계산이 시작되었습니다")
	}
	if d.Busy() || d.Pending() || d.Residual() != 7 {
		t.Fatalf("잔량 대기 상태=(busy=%v pending=%v residual=%d)",
			d.Busy(), d.Pending(), d.Residual())
	}
	if !d.Receive(Event{Kind: KindFill, Qty: -3, AtMS: 1100}) {
		t.Fatal("새 체결과 잔량의 즉시 합산 판단이 시작되지 않았습니다")
	}
	if !d.Busy() || d.Reserved() != 4 || d.Residual() != 0 || d.Pending() {
		t.Fatalf("즉시 합산 상태=(busy=%v reserved=%d residual=%d pending=%v)",
			d.Busy(), d.Reserved(), d.Residual(), d.Pending())
	}
	if d.Receive(Event{Kind: KindAdjust, Qty: 5, AtMS: 1200}) {
		t.Fatal("계산 중 ADJUST가 다음 계산을 즉시 시작했습니다")
	}
	if d.Receive(Event{Kind: KindFill, Qty: 2, AtMS: 1300}) {
		t.Fatal("계산 중 새 체결이 다음 계산을 즉시 시작했습니다")
	}
	if d.Reserved() != 4 || d.Residual() != 7 || !d.Pending() {
		t.Fatalf("계산 중 분리 적립 상태=(reserved=%d residual=%d pending=%v)",
			d.Reserved(), d.Residual(), d.Pending())
	}
	if !d.Complete(true, 1400) {
		t.Fatal("계산 중 분리 적립분의 후속 판단이 시작되지 않았습니다")
	}
	if !d.Busy() || d.Reserved() != 7 || d.Residual() != 0 {
		t.Fatalf("후속 분리 판단 상태=(busy=%v reserved=%d residual=%d)",
			d.Busy(), d.Reserved(), d.Residual())
	}
	if d.Complete(true, 1500) {
		t.Fatal("후속 판단 뒤 새 신호 없이 계산이 시작되었습니다")
	}
}

func TestRestConfirmZeroReturnTriggersOneRejudgement(t *testing.T) {
	d := NewDispatcher()
	if d.Receive(Event{Kind: KindFill, Qty: 0, AtMS: 1000}) {
		t.Fatal("일반 0 수량 체결이 계산을 시작했습니다")
	}
	if d.Receive(Event{Kind: KindReturnNormal, Qty: 0, AtMS: 1100}) {
		t.Fatal("일반 0 정상 반환이 계산을 시작했습니다")
	}
	if d.Busy() || d.Pending() || d.Residual() != 0 {
		t.Fatalf("일반 0 수량 대기 상태=(busy=%v pending=%v residual=%d)",
			d.Busy(), d.Pending(), d.Residual())
	}
	if !d.Receive(Event{Kind: KindRestConfirm, Qty: 0, AtMS: 1200}) {
		t.Fatal("전량 체결 REST 확정 0 반환이 단회 재판단을 시작하지 않았습니다")
	}
	if !d.Busy() || d.Reserved() != 0 || d.Residual() != 0 || d.Pending() {
		t.Fatalf("REST 확정 시작 상태=(busy=%v reserved=%d residual=%d pending=%v)",
			d.Busy(), d.Reserved(), d.Residual(), d.Pending())
	}
	if d.Complete(true, 1300) {
		t.Fatal("REST 확정 재판단이 새 신호 없이 반복되었습니다")
	}

	busy := NewDispatcher()
	if !busy.Receive(Event{Kind: KindFill, Qty: 10, AtMS: 1000}) {
		t.Fatal("첫 +10 체결이 계산을 시작하지 않았습니다")
	}
	if busy.Receive(Event{Kind: KindRestConfirm, Qty: 0, AtMS: 1100}) {
		t.Fatal("계산 중 REST 확정이 다음 계산을 즉시 시작했습니다")
	}
	if busy.Receive(Event{Kind: KindFill, Qty: 0, AtMS: 1150}) {
		t.Fatal("일반 0 수량 체결이 다음 계산을 즉시 시작했습니다")
	}
	if !busy.Pending() {
		t.Fatal("계산 중 REST 확정 신호가 보존되지 않았습니다")
	}
	if !busy.Complete(true, 1200) {
		t.Fatal("계산 중 받은 REST 확정의 후속 판단이 시작되지 않았습니다")
	}
	if !busy.Busy() || busy.Reserved() != 0 {
		t.Fatalf("REST 확정 후속 상태=(busy=%v reserved=%d)", busy.Busy(), busy.Reserved())
	}
	if busy.Complete(true, 1300) {
		t.Fatal("REST 확정 후속 판단이 다시 반복되었습니다")
	}
}

func TestZeroNetGeneralJudgementStillEnters(t *testing.T) {
	d := NewDispatcher()
	if !d.Receive(Event{Kind: KindFill, Qty: 10, AtMS: 1000}) {
		t.Fatal("첫 +10 체결이 계산을 시작하지 않았습니다")
	}
	d.Receive(Event{Kind: KindFill, Qty: -10, AtMS: 1100})
	if !d.Complete(false, 1200) {
		t.Fatal("순량 0 일반 판단이 진입하지 않았습니다")
	}
	if !d.Busy() || d.Reserved() != 0 || d.Residual() != 0 || d.Pending() {
		t.Fatalf("순량 0 진입 상태=(busy=%v reserved=%d residual=%d pending=%v)",
			d.Busy(), d.Reserved(), d.Residual(), d.Pending())
	}
	if d.Complete(true, 1300) {
		t.Fatal("순량 0 판단 뒤 새 신호 없이 추가 계산이 시작되었습니다")
	}
}
