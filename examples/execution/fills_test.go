package execution

import (
	"errors"
	"testing"
)

func TestFillLedgerOutOfOrderAndDuplicate(t *testing.T) {
	ledger := NewFillLedger()
	first := Fill{
		TradeID: "trade-3000",
		OrderID: "order-1",
		TimeMS:  3000,
		Side:    SideBuy,
		Price:   100,
		Qty:     2,
	}
	second := Fill{
		TradeID: "trade-2500",
		OrderID: "order-1",
		TimeMS:  2500,
		Side:    SideBuy,
		Price:   100,
		Qty:     1,
	}

	result, err := ledger.Apply(first)
	if err != nil {
		t.Fatalf("첫 체결 적용 오류: %v", err)
	}
	if result.Outcome != FillApplied || result.Seq != 1 || result.PositionQty != 2 {
		t.Fatalf("첫 체결 결과=%+v", result)
	}

	// 거래소 시각이 더 이른 체결이 나중에 도착해도 수신 순서대로 다음 순번에 반영한다.
	result, err = ledger.Apply(second)
	if err != nil {
		t.Fatalf("역순 체결 적용 오류: %v", err)
	}
	if result.Outcome != FillApplied || result.Seq != 2 || result.PositionQty != 3 {
		t.Fatalf("역순 체결 결과=%+v", result)
	}
	snapshot := ledger.Snapshot()
	if snapshot.Seq != 2 || snapshot.PositionQty != 3 ||
		snapshot.LastAppliedTimeMS != 2500 || snapshot.MaxObservedTimeMS != 3000 {
		t.Fatalf("역순 체결 뒤 장부=%+v", snapshot)
	}

	// 같은 체결의 재수신은 수량과 순번을 바꾸지 않는다.
	for _, duplicate := range []Fill{second, first} {
		result, err = ledger.Apply(duplicate)
		if err != nil {
			t.Fatalf("중복 체결 오류: %v", err)
		}
		if result.Outcome != FillDuplicate || result.Seq != 2 || result.PositionQty != 3 {
			t.Fatalf("중복 체결 결과=%+v", result)
		}
	}
	if got := ledger.Snapshot(); got != snapshot {
		t.Fatalf("중복 체결이 장부를 바꿨습니다: %+v -> %+v", snapshot, got)
	}

	// 같은 식별자에 다른 내용이 오면 모순으로 거부하고 기존 장부를 보존한다.
	conflict := second
	conflict.Qty = 5
	if _, err := ledger.Apply(conflict); !errors.Is(err, ErrFillConflict) {
		t.Fatalf("모순 체결 오류=(%v), want ErrFillConflict", err)
	}
	if got := ledger.Snapshot(); got != snapshot {
		t.Fatalf("모순 체결이 장부를 바꿨습니다: %+v -> %+v", snapshot, got)
	}

	// 그보다 더 이른 매도 체결도 도착 순서대로 순번을 이어 간다.
	third := Fill{
		TradeID: "trade-2000",
		OrderID: "order-1",
		TimeMS:  2000,
		Side:    SideSell,
		Price:   100,
		Qty:     1,
	}
	result, err = ledger.Apply(third)
	if err != nil {
		t.Fatalf("매도 체결 적용 오류: %v", err)
	}
	if result.Outcome != FillApplied || result.Seq != 3 || result.PositionQty != 2 {
		t.Fatalf("매도 체결 결과=%+v", result)
	}
	snapshot = ledger.Snapshot()
	if snapshot.LastAppliedTimeMS != 2000 || snapshot.MaxObservedTimeMS != 3000 {
		t.Fatalf("매도 체결 뒤 시각=%+v", snapshot)
	}

	beforeInvalid := ledger.Snapshot()
	if _, err := ledger.Apply(Fill{}); !errors.Is(err, ErrInvalidFill) {
		t.Fatalf("잘못된 체결 오류=(%v), want ErrInvalidFill", err)
	}
	if got := ledger.Snapshot(); got != beforeInvalid {
		t.Fatalf("잘못된 체결이 장부를 바꿨습니다: %+v -> %+v", beforeInvalid, got)
	}
}
