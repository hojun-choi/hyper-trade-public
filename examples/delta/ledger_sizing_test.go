package deltaexample

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"testing"
)

func mustApply(t *testing.T, ledger *Ledger, event Event) bool {
	t.Helper()
	applied, err := ledger.Apply(event)
	if err != nil {
		t.Fatalf("사건 적용 실패(%s %s): %v", event.Kind, event.Key, err)
	}
	return applied
}

func mustFill(t *testing.T, ledger *Ledger, key string, change int64) {
	t.Helper()
	if !mustApply(t, ledger, Event{Key: key, Kind: KindFill, Change: change}) {
		t.Fatalf("새 체결이 중복으로 처리됐습니다: %s", key)
	}
}

func beginSizing(t *testing.T, ledger *Ledger) *Sizing {
	t.Helper()
	sess, err := ledger.BeginSizing()
	if err != nil {
		t.Fatalf("계산 시작 실패: %v", err)
	}
	return sess
}

func assertSnapshot(t *testing.T, ledger *Ledger, want Snapshot) {
	t.Helper()
	if got := ledger.Snapshot(); got != want {
		t.Fatalf("장부 상태 불일치: got=%+v want=%+v", got, want)
	}
}

func assertOrder(t *testing.T, ledger *Ledger, orderID string, want OrderInfo) {
	t.Helper()
	got, ok := ledger.Order(orderID)
	if !ok {
		t.Fatalf("주문 기록이 없습니다: %s", orderID)
	}
	if got != want {
		t.Fatalf("주문 상태 불일치(%s): got=%+v want=%+v", orderID, got, want)
	}
}

func mustConfirm(t *testing.T, ledger *Ledger, orderID string, basis, filled, want int64) {
	t.Helper()
	got, err := ledger.ConfirmUnfilled(orderID, basis, filled)
	if err != nil || got != want {
		t.Fatalf("미체결 반환 결과=(%d,%v), want (%d,nil)", got, err, want)
	}
}

func wantErr(t *testing.T, label string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: 오류로 거부해야 합니다", label)
	}
}

func TestSizingReserveReturnThenReduce(t *testing.T) {
	// +30, +20으로 50을 만들고 계산 중 +15가 도착한다.
	// 40을 예약한 뒤 미체결 1/4로 10을 반환하고, -20 체결로 15가 된다.
	ledger := NewLedger()
	mustFill(t, ledger, "fill-30", 30)
	mustFill(t, ledger, "fill-20", 20)
	assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: 50, Combined: 50})

	sess := beginSizing(t, ledger)
	assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: 0, Combined: 50, Start: 50, Sizing: true})

	mustFill(t, ledger, "fill-15", 15)
	assertSnapshot(t, ledger, Snapshot{Seq: 3, Active: 15, Combined: 65, Start: 50, Sizing: true})

	if !mustApply(t, ledger, Event{Key: "order-a", Kind: KindReserve, OrderID: "order-a", Change: -40}) {
		t.Fatal("예약 사건이 새 사건으로 적용되지 않았습니다")
	}
	assertSnapshot(t, ledger, Snapshot{Seq: 4, Active: 25, Combined: 25})
	assertOrder(t, ledger, "order-a", OrderInfo{Reserved: 40, Closed: false})

	mustConfirm(t, ledger, "order-a", 4, 3, 10)
	assertSnapshot(t, ledger, Snapshot{Seq: 5, Active: 35, Combined: 35})
	assertOrder(t, ledger, "order-a", OrderInfo{Reserved: 40, Returned: 10, Closed: true})

	// 같은 확정 재시도는 반환을 더하지 않는다.
	mustConfirm(t, ledger, "order-a", 4, 3, 10)
	assertSnapshot(t, ledger, Snapshot{Seq: 5, Active: 35, Combined: 35})

	mustFill(t, ledger, "fill-reduce-20", -20)
	assertSnapshot(t, ledger, Snapshot{Seq: 6, Active: 15, Combined: 15})
	sess.Finish()
	sess.Finish()
	assertSnapshot(t, ledger, Snapshot{Seq: 6, Active: 15, Combined: 15})
}

func TestSizingOppositeFillBoundary(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		reserve, afterReserve int64
	}{
		{"시작 50에 반대 -30, 40 예약", 40, -20},
		{"시작 50에 반대 -30, 25 예약", 25, -5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ledger := NewLedger()
			mustFill(t, ledger, "fill-50", 50)
			sess := beginSizing(t, ledger)
			mustFill(t, ledger, "fill-opposite-30", -30)
			assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: -30, Combined: 20, Start: 50, Sizing: true})

			// 통합 잔량이 20이어도 예약은 계산 시작 장부의 50에서 배분한다.
			mustApply(t, ledger, Event{Key: "order-b", Kind: KindReserve, OrderID: "order-b", Change: -tc.reserve})
			assertSnapshot(t, ledger, Snapshot{Seq: 3, Active: tc.afterReserve, Combined: tc.afterReserve})
			assertOrder(t, ledger, "order-b", OrderInfo{Reserved: tc.reserve, Closed: false})

			mustConfirm(t, ledger, "order-b", 1, 0, tc.reserve)
			assertSnapshot(t, ledger, Snapshot{Seq: 4, Active: 20, Combined: 20})
			assertOrder(t, ledger, "order-b", OrderInfo{Reserved: tc.reserve, Returned: tc.reserve, Closed: true})
			sess.Finish()
		})
	}
}

func TestSizingFailureAndCancelRestore(t *testing.T) {
	t.Run("예약 검증 실패 뒤 취소", func(t *testing.T) {
		ledger := NewLedger()
		mustFill(t, ledger, "fill-10", 10)
		sess := beginSizing(t, ledger)
		mustFill(t, ledger, "fill-during-3", -3)
		assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: -3, Combined: 7, Start: 10, Sizing: true})

		_, err := ledger.Apply(Event{Key: "too-big", Kind: KindReserve, OrderID: "too-big", Change: -11})
		wantErr(t, "잔량을 넘는 예약", err)
		assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: -3, Combined: 7, Start: 10, Sizing: true})
		if _, ok := ledger.Order("too-big"); ok {
			t.Fatal("실패한 예약 주문이 남았습니다")
		}

		sess.Finish()
		sess.Finish()
		// 시작 잔량 10과 도착 체결 -3을 합친 7이 durable 장부에 남는다.
		assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: 7, Combined: 7})
		wantErr(t, "종료된 계산 세션 예약", sess.Reserve("late", -1, nil))
	})

	t.Run("기록 실패 뒤 재시도 한 번 반영", func(t *testing.T) {
		ledger := NewLedger()
		mustFill(t, ledger, "fill-10", 10)
		sess := beginSizing(t, ledger)
		mustFill(t, ledger, "fill-during-3", -3)

		persistErr := errors.New("기록 거부")
		err := sess.Reserve("order-fail", -6, func() error { return persistErr })
		if !errors.Is(err, persistErr) {
			t.Fatalf("기록 실패 오류가 전달되지 않았습니다: %v", err)
		}
		assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: -3, Combined: 7, Start: 10, Sizing: true})
		if _, ok := ledger.Order("order-fail"); ok {
			t.Fatal("기록 실패 예약이 주문을 남겼습니다")
		}

		if err := sess.Reserve("order-fail", -6, nil); err != nil {
			t.Fatalf("예약 재시도 실패: %v", err)
		}
		assertSnapshot(t, ledger, Snapshot{Seq: 3, Active: 1, Combined: 1})
		assertOrder(t, ledger, "order-fail", OrderInfo{Reserved: 6, Closed: false})
		sess.Finish()
		assertSnapshot(t, ledger, Snapshot{Seq: 3, Active: 1, Combined: 1})
	})
}

func TestSizingDuplicatesAndContradictions(t *testing.T) {
	t.Run("계산 중 도착 체결 재시도와 모순", func(t *testing.T) {
		ledger := NewLedger()
		mustFill(t, ledger, "fill-10", 10)
		sess := beginSizing(t, ledger)
		duplicate := Event{Key: "during-dup", Kind: KindFill, Change: 3}
		if !mustApply(t, ledger, duplicate) {
			t.Fatal("첫 도착 체결이 적용되지 않았습니다")
		}
		assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: 3, Combined: 13, Start: 10, Sizing: true})

		if applied, err := ledger.Apply(duplicate); err != nil || applied {
			t.Fatalf("같은 체결 재시도 결과=(%v,%v), want (false,nil)", applied, err)
		}
		_, err := ledger.Apply(Event{Key: "during-dup", Kind: KindFill, Change: 4})
		wantErr(t, "같은 키의 모순 체결", err)
		assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: 3, Combined: 13, Start: 10, Sizing: true})
		sess.Finish()
		assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: 13, Combined: 13})
	})

	t.Run("계산 시작 순번 표식과 예약 재시도", func(t *testing.T) {
		ledger := NewLedger()
		mustFill(t, ledger, "fill-10", 10)
		beginSizing(t, ledger)
		mustFill(t, ledger, "during-3", 3)
		assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: 3, Combined: 13, Start: 10, Sizing: true})

		_, err := ledger.Apply(Event{
			Key: "order-t", Kind: KindReserve, OrderID: "order-t", Change: -6,
			HasThrough: true, Through: 999,
		})
		wantErr(t, "잘못된 계산 시작 순번 표식", err)
		assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: 3, Combined: 13, Start: 10, Sizing: true})

		mustApply(t, ledger, Event{Key: "order-t", Kind: KindReserve, OrderID: "order-t", Change: -6})
		assertSnapshot(t, ledger, Snapshot{Seq: 3, Active: 7, Combined: 7})

		recorded := Event{Key: "order-t", Kind: KindReserve, OrderID: "order-t", Change: -6, HasThrough: true, Through: 1}
		if applied, err := ledger.Apply(recorded); err != nil || applied {
			t.Fatalf("같은 예약 재시도 결과=(%v,%v), want (false,nil)", applied, err)
		}
		recorded.Through = 999
		_, err = ledger.Apply(recorded)
		wantErr(t, "기록된 순번과 다른 예약 재시도", err)
		assertSnapshot(t, ledger, Snapshot{Seq: 3, Active: 7, Combined: 7})
	})
}

func TestSizingOverflowRejected(t *testing.T) {
	t.Run("체결 덧셈 오버플로", func(t *testing.T) {
		ledger := NewLedger()
		mustFill(t, ledger, "fill-max", math.MaxInt64)
		assertSnapshot(t, ledger, Snapshot{Seq: 1, Active: math.MaxInt64, Combined: math.MaxInt64})

		_, err := ledger.Apply(Event{Key: "fill-over", Kind: KindFill, Change: 1})
		wantErr(t, "잔량 덧셈 오버플로", err)
		assertSnapshot(t, ledger, Snapshot{Seq: 1, Active: math.MaxInt64, Combined: math.MaxInt64})
	})

	t.Run("계산 중 활성 합계 오버플로", func(t *testing.T) {
		ledger := NewLedger()
		mustFill(t, ledger, "fill-max", math.MaxInt64)
		sess := beginSizing(t, ledger)
		mustFill(t, ledger, "fill-neg-max", -int64(math.MaxInt64))
		assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: -math.MaxInt64, Combined: 0, Start: math.MaxInt64, Sizing: true})

		_, err := ledger.Apply(Event{Key: "fill-neg-max-2", Kind: KindFill, Change: -int64(math.MaxInt64)})
		wantErr(t, "활성 합계 오버플로", err)
		assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: -math.MaxInt64, Combined: 0, Start: math.MaxInt64, Sizing: true})
		sess.Finish()
		assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: 0, Combined: 0})
	})
}

func TestLedgerConcurrentAccess(t *testing.T) {
	ledger := NewLedger()
	const workers = 80
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			change := int64(1)
			if index%2 == 1 {
				change = -1
			}
			key := fmt.Sprintf("concurrent-%02d", index)
			if _, err := ledger.Apply(Event{Key: key, Kind: KindFill, Change: change}); err != nil {
				errs <- err
				return
			}
			_ = ledger.Snapshot()
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("동시 적용 오류: %v", err)
	}
	assertSnapshot(t, ledger, Snapshot{Seq: workers, Active: 0, Combined: 0})
}
