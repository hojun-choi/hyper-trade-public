package execution

import (
	"errors"
	"fmt"
	"sync"
)

var (
	// ErrInvalidFill은 체결 필수 필드가 빠졌거나 잘못된 경우다.
	ErrInvalidFill = errors.New("execution: 잘못된 체결")
	// ErrFillConflict는 같은 체결 식별자에 다른 내용이 다시 들어온 경우다.
	ErrFillConflict = errors.New("execution: 같은 체결 식별자의 내용이 모순됨")
)

// Fill은 축소 예제의 체결 한 건이다.
// 제품은 주소·코인·원천 경계·수수료 등을 함께 검증하지만 여기서는 핵심 식별자와
// 수량·방향만 다룬다.
type Fill struct {
	TradeID string
	OrderID string
	TimeMS  int64
	Side    Side
	Price   int64
	Qty     int64
}

// FillOutcome은 체결 적용 결과다.
type FillOutcome string

const (
	// FillApplied는 처음 보는 체결을 반영했음을 뜻한다.
	FillApplied FillOutcome = "APPLIED"
	// FillDuplicate는 이미 같은 내용으로 반영한 체결을 다시 받은 경우다.
	FillDuplicate FillOutcome = "DUPLICATE"
)

// FillApplyResult는 체결 적용 뒤의 요약이다.
type FillApplyResult struct {
	Outcome     FillOutcome
	Seq         int64
	PositionQty int64
}

// FillSnapshot은 체결 장부의 현재 요약이다.
type FillSnapshot struct {
	Seq               int64
	PositionQty       int64
	LastAppliedTimeMS int64
	MaxObservedTimeMS int64
}

// FillLedger는 체결을 수신 순서대로 반영하고 중복·모순을 구분한다.
type FillLedger struct {
	mu            sync.Mutex
	seen          map[string]Fill
	seq           int64
	positionQty   int64
	lastAppliedMS int64
	maxObservedMS int64
}

// NewFillLedger는 비어 있는 체결 장부를 만든다.
func NewFillLedger() *FillLedger {
	return &FillLedger{seen: make(map[string]Fill)}
}

func (f Fill) key() string {
	// 제품과 같이 거래소 시각과 거래 ID로 체결을 식별한다.
	return fmt.Sprintf("%d:%s", f.TimeMS, f.TradeID)
}

func validateFill(fill Fill) error {
	if fill.TradeID == "" || fill.OrderID == "" || fill.TimeMS <= 0 ||
		(fill.Side != SideBuy && fill.Side != SideSell) || fill.Price <= 0 || fill.Qty <= 0 {
		return fmt.Errorf("%w: tradeID, orderID, timeMS, side, price, qty를 확인해야 합니다", ErrInvalidFill)
	}
	return nil
}

// Apply는 체결을 수신한 순서대로 반영한다.
//
// 거래소 시각이 앞선 체결보다 작아도 수신 순서대로 순번을 올린다. 같은
// timeMS:tradeID와 같은 내용이 다시 오면 장부를 바꾸지 않고 DUPLICATE를 돌려준다.
// 같은 식별자에 다른 내용이 오면 ErrFillConflict를 돌려주고 기존 장부를 유지한다.
func (l *FillLedger) Apply(fill Fill) (FillApplyResult, error) {
	if err := validateFill(fill); err != nil {
		return FillApplyResult{}, err
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	key := fill.key()
	if previous, ok := l.seen[key]; ok {
		if previous != fill {
			return FillApplyResult{Seq: l.seq, PositionQty: l.positionQty},
				fmt.Errorf("%w: %s", ErrFillConflict, key)
		}
		return FillApplyResult{Outcome: FillDuplicate, Seq: l.seq, PositionQty: l.positionQty}, nil
	}

	l.seen[key] = fill
	l.seq++
	if fill.Side == SideBuy {
		l.positionQty += fill.Qty
	} else {
		l.positionQty -= fill.Qty
	}
	l.lastAppliedMS = fill.TimeMS
	if fill.TimeMS > l.maxObservedMS {
		l.maxObservedMS = fill.TimeMS
	}
	return FillApplyResult{Outcome: FillApplied, Seq: l.seq, PositionQty: l.positionQty}, nil
}

// Snapshot은 현재 체결 장부 요약을 복사해 돌려준다.
func (l *FillLedger) Snapshot() FillSnapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	return FillSnapshot{
		Seq:               l.seq,
		PositionQty:       l.positionQty,
		LastAppliedTimeMS: l.lastAppliedMS,
		MaxObservedTimeMS: l.maxObservedMS,
	}
}
