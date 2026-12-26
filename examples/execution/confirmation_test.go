package execution

import (
	"errors"
	"testing"
)

func requireConfirmSnapshot(t *testing.T, book *ConfirmBook, want ConfirmSnapshot) {
	t.Helper()
	if got := book.Snapshot(); got != want {
		t.Fatalf("원장 상태=%+v, want %+v", got, want)
	}
}

func TestConfirmAcceptWSAndRESTClose(t *testing.T) {
	cases := []struct {
		name           string
		wsQty          int64
		wantAdjustment int64
	}{
		{name: "WS50_REST40", wsQty: 50, wantAdjustment: -10},
		{name: "WS30_REST40", wsQty: 30, wantAdjustment: 10},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			book, err := NewConfirmBook(100)
			if err != nil {
				t.Fatalf("원장 생성 오류: %v", err)
			}

			accepted, err := book.Accept("order-1", 100)
			if err != nil {
				t.Fatalf("주문 접수 오류: %v", err)
			}
			if accepted.Status != ConfirmAccepted || accepted.Reserved != 100 {
				t.Fatalf("접수 확인 상태=%+v", accepted)
			}
			// 접수 확인만으로는 사용액과 포지션이 확정되지 않는다.
			requireConfirmSnapshot(t, book, ConfirmSnapshot{Available: 0, Reserved: 100})

			ws, err := book.ApplyWS("order-1", tc.wsQty)
			if err != nil {
				t.Fatalf("WS 반영 오류: %v", err)
			}
			if ws.Status != ConfirmAccepted || ws.Position != tc.wsQty || ws.Adjustment != 0 || ws.ReturnedDelta != 0 {
				t.Fatalf("WS 결과=%+v", ws)
			}
			requireConfirmSnapshot(t, book, ConfirmSnapshot{
				Available: 0,
				Reserved:  100,
				Used:      0,
				Position:  tc.wsQty,
			})

			duplicateWS, err := book.ApplyWS("order-1", tc.wsQty)
			if err != nil {
				t.Fatalf("중복 WS 반영 오류: %v", err)
			}
			if !duplicateWS.Duplicate || duplicateWS.Position != tc.wsQty {
				t.Fatalf("중복 WS 결과=%+v", duplicateWS)
			}
			requireConfirmSnapshot(t, book, ConfirmSnapshot{
				Available: 0,
				Reserved:  100,
				Used:      0,
				Position:  tc.wsQty,
			})

			closed, err := book.CloseByREST("order-1", 40)
			if err != nil {
				t.Fatalf("REST 종결 오류: %v", err)
			}
			if closed.Status != ConfirmClosed || closed.Position != 40 ||
				closed.Adjustment != tc.wantAdjustment || closed.ReturnedDelta != 60 || closed.Duplicate {
				t.Fatalf("REST 종결 결과=%+v", closed)
			}
			requireConfirmSnapshot(t, book, ConfirmSnapshot{
				Available: 60,
				Reserved:  0,
				Used:      40,
				Position:  40,
			})

			// 같은 종결을 다시 받아도 반환과 보정을 반복하지 않는다.
			duplicateClose, err := book.CloseByREST("order-1", 40)
			if err != nil {
				t.Fatalf("중복 REST 종결 오류: %v", err)
			}
			if !duplicateClose.Duplicate || duplicateClose.Adjustment != 0 ||
				duplicateClose.ReturnedDelta != 0 || duplicateClose.Position != 40 {
				t.Fatalf("중복 REST 종결 결과=%+v", duplicateClose)
			}
			requireConfirmSnapshot(t, book, ConfirmSnapshot{
				Available: 60,
				Reserved:  0,
				Used:      40,
				Position:  40,
			})

			stored, ok := book.Order("order-1")
			if !ok || stored.Status != ConfirmClosed || stored.RestQty != 40 || stored.ReturnedDelta != 60 {
				t.Fatalf("저장 주문 상태=%+v ok=%v", stored, ok)
			}

			if _, err := book.CloseByREST("order-1", 41); !errors.Is(err, ErrCloseConflict) {
				t.Fatalf("다른 종결 수량 오류=(%v), want ErrCloseConflict", err)
			}
			if _, err := book.ApplyWS("order-1", 40); !errors.Is(err, ErrOrderClosed) {
				t.Fatalf("종결 뒤 WS 오류=(%v), want ErrOrderClosed", err)
			}
		})
	}
}

func TestConfirmWSCumulativeNeverDecreases(t *testing.T) {
	book, err := NewConfirmBook(100)
	if err != nil {
		t.Fatalf("원장 생성 오류: %v", err)
	}
	if _, err := book.Accept("order-1", 100); err != nil {
		t.Fatalf("주문 접수 오류: %v", err)
	}
	if _, err := book.ApplyWS("order-1", 50); err != nil {
		t.Fatalf("WS 50 반영 오류: %v", err)
	}

	// 지연된 이전 누계 30이 뒤늦게 와도 포지션과 누계를 거꾸로 줄이지 않는다.
	if _, err := book.ApplyWS("order-1", 30); !errors.Is(err, ErrWSDowngrade) {
		t.Fatalf("역순 누계 오류=(%v), want ErrWSDowngrade", err)
	}
	requireConfirmSnapshot(t, book, ConfirmSnapshot{
		Available: 0,
		Reserved:  100,
		Used:      0,
		Position:  50,
	})
	stored, ok := book.Order("order-1")
	if !ok || stored.WSQty != 50 {
		t.Fatalf("역순 누계 뒤 주문=%+v ok=%v", stored, ok)
	}

	// 같은 누계 50 재전송은 중복으로 무시한다.
	duplicate, err := book.ApplyWS("order-1", 50)
	if err != nil {
		t.Fatalf("WS 50 재전송 오류: %v", err)
	}
	if !duplicate.Duplicate || duplicate.Position != 50 {
		t.Fatalf("WS 재전송 결과=%+v", duplicate)
	}
	requireConfirmSnapshot(t, book, ConfirmSnapshot{
		Available: 0,
		Reserved:  100,
		Used:      0,
		Position:  50,
	})

	closed, err := book.CloseByREST("order-1", 40)
	if err != nil {
		t.Fatalf("REST 종결 오류: %v", err)
	}
	if closed.Position != 40 || closed.Adjustment != -10 || closed.ReturnedDelta != 60 {
		t.Fatalf("종결 결과=%+v", closed)
	}
}

func TestConfirmPendingOrderUsesIndependentAvailable(t *testing.T) {
	book, err := NewConfirmBook(130)
	if err != nil {
		t.Fatalf("원장 생성 오류: %v", err)
	}

	if _, err := book.Accept("order-a", 100); err != nil {
		t.Fatalf("주문 A 접수 오류: %v", err)
	}
	if _, err := book.ApplyWS("order-a", 50); err != nil {
		t.Fatalf("주문 A WS 반영 오류: %v", err)
	}
	// 미체결 주문 A의 WS 잠정 포지션은 예약을 풀거나 가용액으로 합산하지 않는다.
	requireConfirmSnapshot(t, book, ConfirmSnapshot{
		Available: 30,
		Reserved:  100,
		Used:      0,
		Position:  50,
	})

	// A와 독립된 새 가용액 30으로 새 주문 B를 처리한다.
	if _, err := book.Accept("order-b", 30); err != nil {
		t.Fatalf("주문 B 접수 오류: %v", err)
	}
	requireConfirmSnapshot(t, book, ConfirmSnapshot{
		Available: 0,
		Reserved:  130,
		Used:      0,
		Position:  50,
	})

	closedA, err := book.CloseByREST("order-a", 40)
	if err != nil {
		t.Fatalf("주문 A 종결 오류: %v", err)
	}
	if closedA.Position != 40 || closedA.Adjustment != -10 || closedA.ReturnedDelta != 60 {
		t.Fatalf("주문 A 종결 결과=%+v", closedA)
	}
	// A 종결은 A 예약만 해소하고 미결 주문 B의 예약 30은 그대로 둔다.
	requireConfirmSnapshot(t, book, ConfirmSnapshot{
		Available: 60,
		Reserved:  30,
		Used:      40,
		Position:  40,
	})

	storedB, ok := book.Order("order-b")
	if !ok || storedB.Status != ConfirmAccepted || storedB.RestQty != 0 || storedB.Reserved != 30 {
		t.Fatalf("미결 주문 B 상태=%+v ok=%v", storedB, ok)
	}
}
