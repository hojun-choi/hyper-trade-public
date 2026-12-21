package deltaexample

import (
	"math"
	"testing"
)

func TestConfirmUnfilledRetryAndContradiction(t *testing.T) {
	ledger := NewLedger()
	mustFill(t, ledger, "fill-900", 900)
	mustApply(t, ledger, Event{Key: "order-r", Kind: KindReserve, OrderID: "order-r", Change: -900})
	assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: 0, Combined: 0})
	assertOrder(t, ledger, "order-r", OrderInfo{Reserved: 900, Closed: false})

	mustConfirm(t, ledger, "order-r", 900, 300, 600)
	assertSnapshot(t, ledger, Snapshot{Seq: 3, Active: 600, Combined: 600})
	assertOrder(t, ledger, "order-r", OrderInfo{Reserved: 900, Returned: 600, Closed: true})

	// 같은 확정 재시도는 새 반환 사건을 만들지 않는다.
	mustConfirm(t, ledger, "order-r", 900, 300, 600)
	assertSnapshot(t, ledger, Snapshot{Seq: 3, Active: 600, Combined: 600})

	_, err := ledger.ConfirmUnfilled("order-r", 900, 200)
	wantErr(t, "기록된 반환량과 모순된 확정", err)
	_, err = ledger.Apply(Event{Key: "order-r", Kind: KindReturn, OrderID: "other-order", Change: 600})
	wantErr(t, "같은 반환 키의 다른 주문", err)
	assertSnapshot(t, ledger, Snapshot{Seq: 3, Active: 600, Combined: 600})
	assertOrder(t, ledger, "order-r", OrderInfo{Reserved: 900, Returned: 600, Closed: true})
}

func TestConfirmUnfilledZeroReturnClosesOrder(t *testing.T) {
	ledger := NewLedger()
	mustFill(t, ledger, "fill-900", 900)
	mustApply(t, ledger, Event{Key: "order-zero", Kind: KindReserve, OrderID: "order-zero", Change: -900})
	assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: 0, Combined: 0})

	mustConfirm(t, ledger, "order-zero", 900, 900, 0)
	assertSnapshot(t, ledger, Snapshot{Seq: 3, Active: 0, Combined: 0})
	assertOrder(t, ledger, "order-zero", OrderInfo{Reserved: 900, Closed: true})

	// 0 반환도 사건으로 기록되므로 같은 재시도는 통과하고 다른 값은 모순이다.
	mustConfirm(t, ledger, "order-zero", 900, 900, 0)
	_, err := ledger.ConfirmUnfilled("order-zero", 900, 0)
	wantErr(t, "0 반환 뒤 다른 반환량 확정", err)
	_, err = ledger.Apply(Event{Key: "extra-return", Kind: KindReturn, OrderID: "order-zero", Change: 100})
	wantErr(t, "종결 주문의 추가 반환", err)
	assertSnapshot(t, ledger, Snapshot{Seq: 3, Active: 0, Combined: 0})
}

func TestReturnOverReservedAndClosedOrder(t *testing.T) {
	ledger := NewLedger()
	mustFill(t, ledger, "fill-900", 900)
	mustApply(t, ledger, Event{Key: "order-over", Kind: KindReserve, OrderID: "order-over", Change: -600})
	assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: 300, Combined: 300})
	assertOrder(t, ledger, "order-over", OrderInfo{Reserved: 600, Closed: false})

	_, err := ledger.Apply(Event{Key: "return-too-much", Kind: KindReturn, OrderID: "order-over", Change: 601})
	wantErr(t, "예약 수량을 넘는 반환", err)
	assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: 300, Combined: 300})
	assertOrder(t, ledger, "order-over", OrderInfo{Reserved: 600, Closed: false})

	if !mustApply(t, ledger, Event{Key: "return-part", Kind: KindReturn, OrderID: "order-over", Change: 200}) {
		t.Fatal("부분 반환이 새 사건으로 적용되지 않았습니다")
	}
	assertSnapshot(t, ledger, Snapshot{Seq: 3, Active: 500, Combined: 500})
	assertOrder(t, ledger, "order-over", OrderInfo{Reserved: 600, Returned: 200, Closed: true})

	_, err = ledger.Apply(Event{Key: "return-again", Kind: KindReturn, OrderID: "order-over", Change: 100})
	wantErr(t, "종결 주문의 추가 반환", err)
	_, err = ledger.Apply(Event{Key: "reserve-again", Kind: KindReserve, OrderID: "order-over", Change: -100})
	wantErr(t, "종결 주문의 재예약", err)
	assertSnapshot(t, ledger, Snapshot{Seq: 3, Active: 500, Combined: 500})
}

func TestConfirmUnfilledProportionalRoundingAndLargeValues(t *testing.T) {
	large := int64(1) << 62
	basis := int64(1) << 40
	for _, tc := range []struct {
		name                     string
		reserved, unfilled, base int64
		want                     int64
	}{
		{"정확한 사분의 일", 40, 1, 4, 10},
		{"내림 절사", 10, 2, 3, 6},
		{"큰 곱셈 범위", large, basis, basis, large},
		{"최대 정수 경계", math.MaxInt64, math.MaxInt64, math.MaxInt64, math.MaxInt64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := proportionalReturn(tc.reserved, tc.unfilled, tc.base)
			if err != nil || got != tc.want {
				t.Fatalf("비례 반환 결과=(%d,%v), want (%d,nil)", got, err, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		name                     string
		reserved, unfilled, base int64
	}{
		{"기준 0", 10, 0, 0},
		{"기준 음수", 10, 0, -1},
		{"음수 예약", -1, 1, 2},
		{"음수 미체결", 10, -1, 2},
		{"미체결 초과", 10, 3, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := proportionalReturn(tc.reserved, tc.unfilled, tc.base)
			wantErr(t, "잘못된 비례 반환 입력", err)
		})
	}

	// int64 곱셈이 넘치는 크기에서도 실제 확정 경로가 안전하게 반환한다.
	ledger := NewLedger()
	mustFill(t, ledger, "fill-large", large)
	mustApply(t, ledger, Event{Key: "order-large", Kind: KindReserve, OrderID: "order-large", Change: -large})
	assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: 0, Combined: 0})

	mustConfirm(t, ledger, "order-large", basis, 0, large)
	assertSnapshot(t, ledger, Snapshot{Seq: 3, Active: large, Combined: large})
	assertOrder(t, ledger, "order-large", OrderInfo{Reserved: large, Returned: large, Closed: true})
}
