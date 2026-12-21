package deltaexample

import (
	"errors"
	"fmt"
	"math"
)

type sizingState struct {
	start    *Book
	arrivals []Event
	pending  int64
}

// Sizing은 진행 중인 계산 세션이다. Finish는 예약 없이 계산을 취소하며, 계산
// 시작 잔량과 계산 중 도착분을 합친 durable 장부를 그대로 보존한다.
type Sizing struct {
	ledger *Ledger
	state  *sizingState
}

// BeginSizing은 현재 durable 장부를 시작 스냅샷으로 복사하고 활성 잔량을 0부터
// 분리해 기록하기 시작한다. 계산 중 새 사건은 durable 장부와 도착 목록에 각각
// 보존된다.
func (l *Ledger) BeginSizing() (*Sizing, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureLocked()
	if l.sizing != nil {
		return nil, errors.New("이미 Delta 계산이 진행 중입니다")
	}
	l.sizing = &sizingState{start: cloneBook(l.combined)}
	return &Sizing{ledger: l, state: l.sizing}, nil
}

// Finish는 예약이 커밋되지 않은 계산 세션을 정리한다. 계산 시작 잔량에 계산 중
// 도착분을 반영한 durable 장부를 그대로 보존하며, 여러 번 불러도 안전하다.
func (s *Sizing) Finish() {
	if s == nil || s.ledger == nil || s.state == nil {
		return
	}
	l := s.ledger
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sizing == s.state {
		l.sizing = nil
	}
}

// Reserve는 계산 세션을 예약 사건으로 확정한다. persist가 오류를 돌려주면
// 예약을 커밋하지 않고 계산 세션과 durable 장부를 그대로 둔다. nil이면 바로
// 커밋한다.
func (s *Sizing) Reserve(orderID string, change int64, persist func() error) error {
	if s == nil || s.ledger == nil || s.state == nil {
		return errors.New("Delta 계산 세션이 없습니다")
	}
	l := s.ledger
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sizing != s.state {
		return errors.New("이미 종료된 Delta 계산입니다")
	}
	e := Event{Key: orderID, Kind: KindReserve, OrderID: orderID, Change: change}
	candidate, err := l.computeReserveCandidateLocked(e)
	if err != nil {
		return err
	}
	if persist != nil {
		if err := persist(); err != nil {
			return err
		}
	}
	l.combined = candidate
	l.sizing = nil
	return nil
}

// computeReserveCandidateLocked는 현재 세션을 바꾸지 않고 예약 확정 뒤의 장부
// 후보를 만든다. 오류가 나면 호출자는 기존 계산 세션을 유지한다.
func (l *Ledger) computeReserveCandidateLocked(raw Event) (*Book, error) {
	if l.sizing == nil {
		return nil, errors.New("진행 중인 Delta 계산이 없습니다")
	}
	e := normalizeEvent(raw)
	if e.Kind != KindReserve {
		return nil, fmt.Errorf("계산 확정에는 RESERVE 사건만 사용할 수 있습니다: %q", e.Kind)
	}
	if len(l.sizing.arrivals) == 0 {
		// 계산 시작 뒤 새 사건이 없으면 durable 장부에 바로 예약한다.
		candidate := cloneBook(l.combined)
		applied, err := applyEvent(candidate, e)
		if err != nil {
			return nil, err
		}
		if !applied {
			return nil, errors.New("이미 적용한 RESERVE 사건입니다")
		}
		return candidate, nil
	}

	through := l.sizing.start.seq
	if e.HasThrough && e.Through != through {
		return nil, fmt.Errorf("Delta 계산 시작 순번 불일치: 받은 %d 기대 %d", e.Through, through)
	}
	e.HasThrough = true
	e.Through = through

	// 실제 예약 배분은 계산 시작 장부에서만 계산한다. 계산 중 도착분은 아래에서
	// 원래 순서로 다시 적용한다.
	used := cloneBook(l.sizing.start)
	applied, err := applyEvent(used, e)
	if err != nil {
		return nil, err
	}
	if !applied {
		return nil, errors.New("이미 소비한 계산 몫입니다")
	}

	// 시작 장부의 미예약 잔여는 새 도착분의 반대 상계에서 바로 소비되지 않도록
	// 임시 귀속한다. 도착분을 모두 반영한 뒤 이 잔여를 풀어 자투리만 상계한다.
	rest := used.balance
	if rest != 0 {
		lockChange, err := checkedNeg(rest)
		if err != nil {
			return nil, err
		}
		if err := applyReserveCore(used, "", lockChange); err != nil {
			return nil, err
		}
		used.balance, err = checkedAdd(used.balance, lockChange)
		if err != nil {
			return nil, err
		}
	}

	// 예약 사건은 계산 중 도착분 뒤에 기록되므로 순번을 시작 순번부터 다시 매긴다.
	used.seq = l.sizing.start.seq
	for _, arrival := range l.sizing.arrivals {
		applied, err := applyEvent(used, arrival)
		if err != nil {
			return nil, err
		}
		if !applied {
			return nil, errors.New("계산 중 중복 Delta 사건")
		}
	}

	if rest != 0 {
		if err := applyReturnCore(used, "", rest); err != nil {
			return nil, err
		}
		used.balance, err = checkedAdd(used.balance, rest)
		if err != nil {
			return nil, err
		}
		// 임시 귀속 주문은 실제 주문이 아니므로 기록을 남기지 않는다.
		delete(used.orders, "")
	}
	if used.seq == math.MaxInt64 {
		return nil, errOverflow
	}
	used.seq++
	return used, nil
}
