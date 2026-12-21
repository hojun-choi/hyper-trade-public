package capital

import (
	"errors"
	"fmt"
	"sync"
	"testing"
)

func requireSnapshot(t *testing.T, ledger *Ledger, accountID string, available, reserved int64) {
	t.Helper()
	snapshot, err := ledger.Snapshot(accountID)
	if err != nil {
		t.Fatalf("스냅샷 조회 실패: %v", err)
	}
	if snapshot.Available != available || snapshot.Reserved != reserved {
		t.Fatalf("잔액 불일치: got available=%d reserved=%d, want available=%d reserved=%d",
			snapshot.Available, snapshot.Reserved, available, reserved)
	}
}

func TestConcurrentReservePreventsOverspend(t *testing.T) {
	ledger, err := NewLedger(map[string]int64{"acc-1": 100})
	if err != nil {
		t.Fatalf("원장 생성 실패: %v", err)
	}

	const workers = 20
	const amount int64 = 10
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]ReserveResult, workers)
	errs := make([]error, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i], errs[i] = ledger.Reserve("acc-1", fmt.Sprintf("reserve-%02d", i), amount)
		}(i)
	}
	close(start)
	wg.Wait()

	applied := 0
	insufficient := 0
	var acceptedTotal int64
	for i := 0; i < workers; i++ {
		switch {
		case errs[i] == nil && results[i].Status == ReserveApplied:
			applied++
			acceptedTotal += results[i].Amount
		case errors.Is(errs[i], ErrInsufficient):
			insufficient++
		default:
			t.Fatalf("예상하지 못한 결과: i=%d result=%+v err=%v", i, results[i], errs[i])
		}
	}

	if applied != 10 || insufficient != 10 {
		t.Fatalf("동시 예약 결과 불일치: applied=%d insufficient=%d", applied, insufficient)
	}
	if acceptedTotal != 100 {
		t.Fatalf("예약 합계 불일치: accepted=%d, want=100", acceptedTotal)
	}
	requireSnapshot(t, ledger, "acc-1", 0, 100)
}

func TestReserveDuplicateAndRelease(t *testing.T) {
	ledger, err := NewLedger(map[string]int64{"acc-1": 100})
	if err != nil {
		t.Fatalf("원장 생성 실패: %v", err)
	}

	if _, err := ledger.Reserve("acc-1", "zero", 0); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("0 금액 예약은 ErrInvalidAmount여야 합니다: %v", err)
	}
	if _, err := ledger.Reserve("acc-1", "", 10); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("빈 예약 키는 ErrInvalidKey여야 합니다: %v", err)
	}
	if _, err := ledger.Reserve("missing", "reserve-a", 10); !errors.Is(err, ErrUnknownAccount) {
		t.Fatalf("없는 계좌는 ErrUnknownAccount여야 합니다: %v", err)
	}

	first, err := ledger.Reserve("acc-1", "reserve-a", 60)
	if err != nil || first.Status != ReserveApplied {
		t.Fatalf("첫 예약 실패: result=%+v err=%v", first, err)
	}
	requireSnapshot(t, ledger, "acc-1", 40, 60)

	duplicate, err := ledger.Reserve("acc-1", "reserve-a", 60)
	if err != nil || duplicate.Status != ReserveDuplicate {
		t.Fatalf("같은 예약 재요청은 DUPLICATE여야 합니다: result=%+v err=%v", duplicate, err)
	}
	requireSnapshot(t, ledger, "acc-1", 40, 60)

	if _, err := ledger.Reserve("acc-1", "reserve-a", 50); !errors.Is(err, ErrReservationConflict) {
		t.Fatalf("같은 키의 다른 금액은 ErrReservationConflict여야 합니다: %v", err)
	}
	requireSnapshot(t, ledger, "acc-1", 40, 60)

	if _, err := ledger.Reserve("acc-1", "reserve-b", 50); !errors.Is(err, ErrInsufficient) {
		t.Fatalf("가용 잔액 초과 예약은 ErrInsufficient여야 합니다: %v", err)
	}
	requireSnapshot(t, ledger, "acc-1", 40, 60)

	second, err := ledger.Reserve("acc-1", "reserve-c", 40)
	if err != nil || second.Status != ReserveApplied {
		t.Fatalf("정확한 잔액 예약 실패: result=%+v err=%v", second, err)
	}
	requireSnapshot(t, ledger, "acc-1", 0, 100)

	released, err := ledger.Release("acc-1", "reserve-a")
	if err != nil || released.Status != ReleaseApplied {
		t.Fatalf("첫 해제 실패: result=%+v err=%v", released, err)
	}
	requireSnapshot(t, ledger, "acc-1", 60, 40)

	releasedAgain, err := ledger.Release("acc-1", "reserve-a")
	if err != nil || releasedAgain.Status != ReleaseDuplicate {
		t.Fatalf("중복 해제는 DUPLICATE여야 합니다: result=%+v err=%v", releasedAgain, err)
	}
	requireSnapshot(t, ledger, "acc-1", 60, 40)

	if _, err := ledger.Release("acc-1", "missing"); !errors.Is(err, ErrUnknownReservation) {
		t.Fatalf("없는 예약 해제는 ErrUnknownReservation여야 합니다: %v", err)
	}

	replayed, err := ledger.Reserve("acc-1", "reserve-a", 60)
	if err != nil || replayed.Status != ReserveDuplicate {
		t.Fatalf("해제된 키의 같은 재요청은 DUPLICATE여야 합니다: result=%+v err=%v", replayed, err)
	}
	requireSnapshot(t, ledger, "acc-1", 60, 40)
}

func TestConcurrentReleaseRefundsOnce(t *testing.T) {
	ledger, err := NewLedger(map[string]int64{"acc-1": 100})
	if err != nil {
		t.Fatalf("원장 생성 실패: %v", err)
	}
	if _, err := ledger.Reserve("acc-1", "reserve-a", 70); err != nil {
		t.Fatalf("예약 실패: %v", err)
	}
	requireSnapshot(t, ledger, "acc-1", 30, 70)

	const workers = 20
	start := make(chan struct{})
	var wg sync.WaitGroup
	statuses := make([]ReleaseStatus, workers)
	errs := make([]error, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			result, err := ledger.Release("acc-1", "reserve-a")
			statuses[i] = result.Status
			errs[i] = err
		}(i)
	}
	close(start)
	wg.Wait()

	applied := 0
	duplicate := 0
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("동시 해제 오류: i=%d err=%v", i, errs[i])
		}
		switch statuses[i] {
		case ReleaseApplied:
			applied++
		case ReleaseDuplicate:
			duplicate++
		default:
			t.Fatalf("예상하지 못한 해제 상태: i=%d status=%q", i, statuses[i])
		}
	}

	if applied != 1 || duplicate != workers-1 {
		t.Fatalf("동시 해제 결과 불일치: applied=%d duplicate=%d", applied, duplicate)
	}
	requireSnapshot(t, ledger, "acc-1", 100, 0)
}
