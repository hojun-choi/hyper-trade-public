// 자금 예약 발췌·축소 예제
//
// 발췌: 제품의 같은 계좌 자금 예약에서 잔액 부족 거절, 같은 예약 키 중복 차감 방지,
// 예약 해제 시 1회 반환과 중복 해제 방지 흐름을 단일 계좌 잔액 모델로 옮겼다.
//
// 축소 경계: 실제 구현의 28,8 고정소수점 10진수, 여러 구획(bucket)·청구(claim),
// DB 트랜잭션·재시작 복구·거래소 잔고 대사는 생략했다. 금액은 int64 최소 단위로
// 계산하며, 계좌별 잠금으로 같은 계좌의 예약과 해제를 직렬화한다.
package capital

import (
	"errors"
	"sync"
)

var (
	ErrInvalidAccount      = errors.New("capital: 계좌 식별자가 비어 있습니다")
	ErrInvalidBalance      = errors.New("capital: 초기 잔액은 음수일 수 없습니다")
	ErrInvalidAmount       = errors.New("capital: 예약 금액은 0보다 커야 합니다")
	ErrInvalidKey          = errors.New("capital: 예약 키가 비어 있습니다")
	ErrUnknownAccount      = errors.New("capital: 알 수 없는 계좌입니다")
	ErrInsufficient        = errors.New("capital: 가용 잔액이 부족합니다")
	ErrReservationConflict = errors.New("capital: 같은 예약 키에 다른 금액이 사용되었습니다")
	ErrUnknownReservation  = errors.New("capital: 알 수 없는 예약입니다")
)

// ReserveStatus는 예약 요청 처리 결과다.
type ReserveStatus string

const (
	ReserveApplied   ReserveStatus = "APPLIED"
	ReserveDuplicate ReserveStatus = "DUPLICATE"
)

// ReleaseStatus는 예약 해제 요청 처리 결과다.
type ReleaseStatus string

const (
	ReleaseApplied   ReleaseStatus = "APPLIED"
	ReleaseDuplicate ReleaseStatus = "DUPLICATE"
)

// ReserveResult는 예약 요청의 처리 상태와 금액이다.
type ReserveResult struct {
	Status ReserveStatus
	Amount int64
}

// ReleaseResult는 해제 요청의 처리 상태와 반환 금액이다.
type ReleaseResult struct {
	Status ReleaseStatus
	Amount int64
}

// Snapshot은 특정 계좌의 현재 가용 잔액과 예약 잔액이다.
type Snapshot struct {
	Available int64
	Reserved  int64
}

type reservation struct {
	amount   int64
	released bool
}

type account struct {
	mu           sync.Mutex
	available    int64
	reserved     int64
	reservations map[string]*reservation
}

// Ledger는 계좌별 잔액과 예약 기록을 보관한다.
type Ledger struct {
	mu       sync.Mutex
	accounts map[string]*account
}

// NewLedger는 계좌별 초기 가용 잔액으로 원장을 만든다.
func NewLedger(initial map[string]int64) (*Ledger, error) {
	ledger := &Ledger{accounts: make(map[string]*account, len(initial))}
	for accountID, balance := range initial {
		if accountID == "" {
			return nil, ErrInvalidAccount
		}
		if balance < 0 {
			return nil, ErrInvalidBalance
		}
		ledger.accounts[accountID] = &account{
			available:    balance,
			reservations: make(map[string]*reservation),
		}
	}
	return ledger, nil
}

func (l *Ledger) lookup(accountID string) (*account, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	acc, ok := l.accounts[accountID]
	if !ok {
		return nil, ErrUnknownAccount
	}
	return acc, nil
}

// Reserve는 같은 계좌 잔액에서 예약 금액을 차감한다.
// 같은 예약 키와 같은 금액의 재요청은 원장을 바꾸지 않고 DUPLICATE를 돌려준다.
// 같은 예약 키에 다른 금액이 들어오면 모순으로 거절한다.
func (l *Ledger) Reserve(accountID, key string, amount int64) (ReserveResult, error) {
	if amount <= 0 {
		return ReserveResult{}, ErrInvalidAmount
	}
	if key == "" {
		return ReserveResult{}, ErrInvalidKey
	}
	acc, err := l.lookup(accountID)
	if err != nil {
		return ReserveResult{}, err
	}

	acc.mu.Lock()
	defer acc.mu.Unlock()

	if existing, ok := acc.reservations[key]; ok {
		if existing.amount != amount {
			return ReserveResult{}, ErrReservationConflict
		}
		// 해제된 키의 같은 요청도 다시 차감하지 않는다.
		return ReserveResult{Status: ReserveDuplicate, Amount: existing.amount}, nil
	}
	if amount > acc.available {
		return ReserveResult{Amount: amount}, ErrInsufficient
	}

	acc.available -= amount
	acc.reserved += amount
	acc.reservations[key] = &reservation{amount: amount}
	return ReserveResult{Status: ReserveApplied, Amount: amount}, nil
}

// Release는 예약 금액을 가용 잔액으로 한 번만 돌려준다.
// 이미 해제된 키의 재요청은 두 번 반환하지 않고 DUPLICATE를 돌려준다.
func (l *Ledger) Release(accountID, key string) (ReleaseResult, error) {
	if key == "" {
		return ReleaseResult{}, ErrInvalidKey
	}
	acc, err := l.lookup(accountID)
	if err != nil {
		return ReleaseResult{}, err
	}

	acc.mu.Lock()
	defer acc.mu.Unlock()

	existing, ok := acc.reservations[key]
	if !ok {
		return ReleaseResult{}, ErrUnknownReservation
	}
	if existing.released {
		return ReleaseResult{Status: ReleaseDuplicate, Amount: existing.amount}, nil
	}

	existing.released = true
	acc.reserved -= existing.amount
	acc.available += existing.amount
	return ReleaseResult{Status: ReleaseApplied, Amount: existing.amount}, nil
}

// Snapshot은 계좌의 현재 가용 잔액과 예약 잔액을 반환한다.
func (l *Ledger) Snapshot(accountID string) (Snapshot, error) {
	acc, err := l.lookup(accountID)
	if err != nil {
		return Snapshot{}, err
	}
	acc.mu.Lock()
	defer acc.mu.Unlock()
	return Snapshot{Available: acc.available, Reserved: acc.reserved}, nil
}
