package recovery

import (
	"errors"
	"testing"
)

type historyRecorder struct {
	calls  int
	fromMS []int64
	page   FillPage
	err    error
}

func (h *historyRecorder) Fetch(fromMS int64) (FillPage, error) {
	h.calls++
	h.fromMS = append(h.fromMS, fromMS)
	return h.page, h.err
}

func newTestPosition(t *testing.T, storedQty, sourceStartMS int64, applied map[string]int64) *Position {
	t.Helper()
	position, err := NewPosition("acct-1", "trade-1", storedQty, sourceStartMS, applied)
	if err != nil {
		t.Fatalf("수량 대조 상태 생성 오류: %v", err)
	}
	return position
}

func attributedFill(id string, timeMS, qty int64) ExchangeFill {
	return ExchangeFill{
		FillID:    id,
		AccountID: "acct-1",
		TradeID:   "trade-1",
		OrderID:   "order-" + id,
		TimeMS:    timeMS,
		Qty:       qty,
	}
}

func TestRangeMatchingQtySkipsHistoryAndManualChecksFromStart(t *testing.T) {
	position := newTestPosition(t, 10, 1000, map[string]int64{"buy-10": 10})
	history := &historyRecorder{
		page: FillPage{
			Complete: true,
			Fills:    []ExchangeFill{attributedFill("buy-10", 1000, 10)},
		},
	}

	outcome := position.Reconcile(PositionRequest{RESTQty: 10}, history.Fetch)
	if outcome.Action != PositionSkipHistory || outcome.CorrectedQty != 0 {
		t.Fatalf("수량 일치 결과=%+v, want SKIP_HISTORY", outcome)
	}
	if history.calls != 0 || position.StoredQty() != 10 {
		t.Fatalf("수량 일치인데 이력을 조회했습니다: calls=%d stored=%d", history.calls, position.StoredQty())
	}

	// 수동 복구는 저장 수량이 같아도 원천 주기 시작부터 이력을 다시 대조한다.
	outcome = position.Reconcile(PositionRequest{RESTQty: 10, Manual: true}, history.Fetch)
	if outcome.Action != PositionReconciled || outcome.CorrectedQty != 0 || outcome.HistoryFromMS != 1000 {
		t.Fatalf("수동 복구 결과=%+v", outcome)
	}
	if history.calls != 1 || len(history.fromMS) != 1 || history.fromMS[0] != 1000 {
		t.Fatalf("수동 복구 조회=%+v, want fromMS=1000", history.fromMS)
	}
	if position.StoredQty() != 10 {
		t.Fatalf("수동 복구 뒤 저장 수량=%d, want 10", position.StoredQty())
	}
}

func TestRangeMismatchUsesOnlyAttributedExchangeFillsOnce(t *testing.T) {
	position := newTestPosition(t, 10, 1000, map[string]int64{"buy-10": 10})
	otherAccount := attributedFill("sell-other-account", 1250, -99)
	otherAccount.AccountID = "acct-2"
	otherTrade := attributedFill("sell-other-trade", 1260, -50)
	otherTrade.TradeID = "trade-2"

	history := &historyRecorder{
		page: FillPage{
			Complete: true,
			Fills: []ExchangeFill{
				attributedFill("buy-10", 1000, 10),
				attributedFill("sell-3", 1200, -3),
				attributedFill("sell-3", 1200, -3),
				otherAccount,
				otherTrade,
				attributedFill("before-start", 999, -7),
			},
		},
	}

	outcome := position.Reconcile(PositionRequest{RESTQty: 7}, history.Fetch)
	if outcome.Action != PositionReconciled || outcome.CorrectedQty != -3 || outcome.HistoryFromMS != 1000 {
		t.Fatalf("불일치 보정 결과=%+v", outcome)
	}
	if position.StoredQty() != 7 {
		t.Fatalf("보정 뒤 저장 수량=%d, want 7", position.StoredQty())
	}
	if history.calls != 1 || history.fromMS[0] != 1000 {
		t.Fatalf("불일치 조회=%+v, want calls=1 fromMS=1000", history.fromMS)
	}

	// 다시 대조해도 저장 수량이 일치하므로 이력을 생략하고 보정하지 않는다.
	outcome = position.Reconcile(PositionRequest{RESTQty: 7}, history.Fetch)
	if outcome.Action != PositionSkipHistory || outcome.CorrectedQty != 0 || history.calls != 1 {
		t.Fatalf("재호출 결과=%+v calls=%d", outcome, history.calls)
	}
	if position.StoredQty() != 7 {
		t.Fatalf("재호출 뒤 저장 수량=%d, want 7", position.StoredQty())
	}

	// 수동 재대조에서도 이미 반영한 매도 3을 다시 계산하지 않는다.
	outcome = position.Reconcile(PositionRequest{RESTQty: 7, Manual: true}, history.Fetch)
	if outcome.Action != PositionReconciled || outcome.CorrectedQty != 0 || history.calls != 2 {
		t.Fatalf("수동 재대조 결과=%+v calls=%d", outcome, history.calls)
	}
	if position.StoredQty() != 7 {
		t.Fatalf("수동 재대조 뒤 저장 수량=%d, want 7", position.StoredQty())
	}
}

func TestRangeSameFillIDDifferentQtyHolds(t *testing.T) {
	t.Run("같은 응답 안 모순", func(t *testing.T) {
		position := newTestPosition(t, 10, 1000, map[string]int64{"buy-10": 10})
		history := &historyRecorder{
			page: FillPage{
				Complete: true,
				Fills: []ExchangeFill{
					attributedFill("sell-3", 1200, -3),
					attributedFill("sell-3", 1200, -4),
				},
			},
		}
		outcome := position.Reconcile(PositionRequest{RESTQty: 7}, history.Fetch)
		if outcome.Action != PositionHold || outcome.Reason == "" || position.StoredQty() != 10 {
			t.Fatalf("응답 내 모순 결과=%+v stored=%d", outcome, position.StoredQty())
		}

		history.page = FillPage{Complete: true, Fills: []ExchangeFill{attributedFill("sell-3", 1200, -3)}}
		outcome = position.Reconcile(PositionRequest{RESTQty: 7}, history.Fetch)
		if outcome.Action != PositionReconciled || outcome.CorrectedQty != -3 || position.StoredQty() != 7 {
			t.Fatalf("모순 해소 뒤 결과=%+v stored=%d", outcome, position.StoredQty())
		}
	})

	t.Run("기존 반영값과 모순", func(t *testing.T) {
		position := newTestPosition(t, 7, 1000, map[string]int64{"buy-10": 10, "sell-3": -3})
		history := &historyRecorder{
			page: FillPage{
				Complete: true,
				Fills:    []ExchangeFill{attributedFill("sell-3", 1200, -4)},
			},
		}
		outcome := position.Reconcile(PositionRequest{RESTQty: 7, Manual: true}, history.Fetch)
		if outcome.Action != PositionHold || outcome.Reason == "" || position.StoredQty() != 7 {
			t.Fatalf("기존 값 모순 결과=%+v stored=%d", outcome, position.StoredQty())
		}
	})
}

func TestRangeHoldOnInsufficientEvidenceThenRecover(t *testing.T) {
	position := newTestPosition(t, 10, 1000, map[string]int64{"buy-10": 10})
	history := &historyRecorder{err: errors.New("이력 조회 실패")}
	outcome := position.Reconcile(PositionRequest{RESTQty: 7}, history.Fetch)
	if outcome.Action != PositionHold || outcome.Reason == "" || position.StoredQty() != 10 {
		t.Fatalf("조회 실패 결과=%+v stored=%d", outcome, position.StoredQty())
	}

	history.err = nil
	history.page = FillPage{Complete: false}
	outcome = position.Reconcile(PositionRequest{RESTQty: 7}, history.Fetch)
	if outcome.Action != PositionHold || outcome.Reason == "" || position.StoredQty() != 10 {
		t.Fatalf("불완전 이력 결과=%+v stored=%d", outcome, position.StoredQty())
	}

	// 이력은 완전하지만 현재 수량 차이를 설명하지 못해도 보정하지 않는다.
	history.page = FillPage{Complete: true}
	outcome = position.Reconcile(PositionRequest{RESTQty: 7}, history.Fetch)
	if outcome.Action != PositionHold || outcome.CorrectedQty != 0 || position.StoredQty() != 10 {
		t.Fatalf("설명 불가 차이 결과=%+v stored=%d", outcome, position.StoredQty())
	}

	// 근거가 채워지면 같은 상태에서 누락 매도 3만 한 번 보정한다.
	history.page = FillPage{Complete: true, Fills: []ExchangeFill{attributedFill("sell-3", 1300, -3)}}
	outcome = position.Reconcile(PositionRequest{RESTQty: 7}, history.Fetch)
	if outcome.Action != PositionReconciled || outcome.CorrectedQty != -3 || position.StoredQty() != 7 {
		t.Fatalf("근거 보완 뒤 결과=%+v stored=%d", outcome, position.StoredQty())
	}
	if history.calls != 4 {
		t.Fatalf("이력 조회 횟수=%d, want 4", history.calls)
	}
}

func TestRangeExitReturnsGoalOnly(t *testing.T) {
	position := newTestPosition(t, 10, 1000, map[string]int64{"buy-10": 10})
	history := &historyRecorder{page: FillPage{Complete: true}}

	outcome := position.Reconcile(PositionRequest{RESTQty: 7, Manual: true, Exit: true}, history.Fetch)
	if outcome.Action != PositionExitFirst || outcome.TargetQty != 0 || outcome.Reason == "" {
		t.Fatalf("종료 우선 결과=%+v", outcome)
	}
	// 종료 동작은 목표만 반환한다. 청산 실행 여부는 이 예제가 판단하지 않는다.
	if history.calls != 0 || position.StoredQty() != 10 {
		t.Fatalf("종료 우선인데 이력을 조회했거나 수량을 바꿨습니다: calls=%d stored=%d",
			history.calls, position.StoredQty())
	}

	outcome = position.Reconcile(PositionRequest{RESTQty: 10, Exit: true}, history.Fetch)
	if outcome.Action != PositionExitFirst || outcome.TargetQty != 0 {
		t.Fatalf("수량 일치 종료 결과=%+v", outcome)
	}
}
