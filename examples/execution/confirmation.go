package execution

// 이 파일은 단가 1의 매수 전용 간소화 예제다. 가용 금액과 포지션 수량을 같은 단위로
// 다루며 매도 주문이나 별도 예약 자원(매도 가능 수량 등)은 모델링하지 않는다.

import (
	"errors"
	"fmt"
)

var (
	// ErrConfirmAmount는 확정 수량이 허용 범위를 벗어난 경우다.
	ErrConfirmAmount = errors.New("execution: 확정 수량이 올바르지 않습니다")
	// ErrConfirmFunds는 예약할 가용 금액이 부족한 경우다.
	ErrConfirmFunds = errors.New("execution: 가용 금액이 부족합니다")
	// ErrOrderExists는 같은 주문 식별자를 다시 접수한 경우다.
	ErrOrderExists = errors.New("execution: 이미 접수한 주문입니다")
	// ErrOrderClosed는 이미 종결된 주문에 WS 체결을 반영한 경우다.
	ErrOrderClosed = errors.New("execution: 이미 종결된 주문입니다")
	// ErrWSDowngrade는 WS 체결 누계가 이전 누계보다 줄어든 경우다.
	ErrWSDowngrade = errors.New("execution: WS 체결 누계는 이전보다 줄어들 수 없습니다")
	// ErrCloseConflict는 종결된 주문의 REST 확정 수량이 기존과 다른 경우다.
	ErrCloseConflict = errors.New("execution: 이미 종결한 주문의 확정 수량이 다릅니다")
)

// ConfirmStatus는 주문 확인 단계다.
// ACCEPTED는 거래소 접수 확인일 뿐 최종 체결 확정이 아니다.
type ConfirmStatus string

const (
	ConfirmAccepted ConfirmStatus = "ACCEPTED"
	ConfirmClosed   ConfirmStatus = "CLOSED"
)

// ConfirmOrder는 매수 주문 한 건의 예약·잠정 포지션·REST 확정 상태다.
type ConfirmOrder struct {
	OrderID       string
	Qty           int64
	Reserved      int64
	WSQty         int64
	RestQty       int64
	ReturnedDelta int64
	Status        ConfirmStatus
}

// ConfirmResult는 체결 반영이나 종결 처리 뒤의 요약이다.
// Adjustment와 ReturnedDelta는 이번 호출에서 새로 반영한 몫만 담는다.
type ConfirmResult struct {
	OrderID       string
	Status        ConfirmStatus
	Position      int64
	Adjustment    int64
	ReturnedDelta int64
	Duplicate     bool
}

// ConfirmSnapshot은 계좌의 가용·예약·사용 금액과 잠정 포지션이다.
type ConfirmSnapshot struct {
	Available int64
	Reserved  int64
	Used      int64
	Position  int64
}

// ConfirmBook은 접수 확인, WS 잠정 반영, REST 최종 체결 확정을 구분하는 매수 전용 축소 원장이다.
type ConfirmBook struct {
	available int64
	reserved  int64
	used      int64
	position  int64
	orders    map[string]*ConfirmOrder
}

// NewConfirmBook은 초기 가용 금액으로 원장을 만든다.
func NewConfirmBook(initialAvailable int64) (*ConfirmBook, error) {
	if initialAvailable < 0 {
		return nil, ErrConfirmAmount
	}
	return &ConfirmBook{available: initialAvailable, orders: make(map[string]*ConfirmOrder)}, nil
}

// Accept는 매수 주문을 접수 확인하고 금액을 예약한다.
// 접수 확인만으로 포지션이나 사용액을 확정하지 않는다.
func (b *ConfirmBook) Accept(orderID string, qty int64) (ConfirmOrder, error) {
	if orderID == "" || qty <= 0 {
		return ConfirmOrder{}, fmt.Errorf("%w: orderID, qty를 확인해야 합니다", ErrInvalidRequest)
	}
	if _, ok := b.orders[orderID]; ok {
		return ConfirmOrder{}, fmt.Errorf("%w: %s", ErrOrderExists, orderID)
	}
	if qty > b.available {
		return ConfirmOrder{}, ErrConfirmFunds
	}

	b.available -= qty
	b.reserved += qty
	order := &ConfirmOrder{
		OrderID:  orderID,
		Qty:      qty,
		Reserved: qty,
		Status:   ConfirmAccepted,
	}
	b.orders[orderID] = order
	return *order, nil
}

// ApplyWS는 우리 주문의 WS 체결 누계를 포지션에만 잠정 반영한다.
// 누계는 늘어나거나 같을 때만 받으며, 줄어든 재전송은 거절하고 상태를 유지한다.
// 예약·사용액·가용액·반환 Delta는 바꾸지 않는다.
func (b *ConfirmBook) ApplyWS(orderID string, cumulativeQty int64) (ConfirmResult, error) {
	order, ok := b.orders[orderID]
	if !ok {
		return ConfirmResult{}, fmt.Errorf("%w: %s", ErrOrderNotFound, orderID)
	}
	if order.Status != ConfirmAccepted {
		return ConfirmResult{}, ErrOrderClosed
	}
	if cumulativeQty < 0 || cumulativeQty > order.Qty {
		return ConfirmResult{}, ErrConfirmAmount
	}
	if cumulativeQty < order.WSQty {
		return ConfirmResult{}, ErrWSDowngrade
	}

	delta := cumulativeQty - order.WSQty
	if delta == 0 {
		return ConfirmResult{
			OrderID:   orderID,
			Status:    order.Status,
			Position:  b.position,
			Duplicate: true,
		}, nil
	}
	order.WSQty = cumulativeQty
	b.position += delta
	return ConfirmResult{
		OrderID:  orderID,
		Status:   order.Status,
		Position: b.position,
	}, nil
}

// CloseByREST는 REST 확정 체결 누계로 주문을 종결한다.
//
// 캐시에 먼저 반영한 WS 잠정량과 REST 확정량의 차이만 포지션에 보정한다.
// 예약은 전액 해소하고 확정 사용액만 남기며, 미체결 몫은 매수 Delta로 한 번만
// 반환한다. 같은 확정 수량을 다시 받으면 변경 없이 무시한다.
func (b *ConfirmBook) CloseByREST(orderID string, restQty int64) (ConfirmResult, error) {
	order, ok := b.orders[orderID]
	if !ok {
		return ConfirmResult{}, fmt.Errorf("%w: %s", ErrOrderNotFound, orderID)
	}
	if restQty < 0 || restQty > order.Qty {
		return ConfirmResult{}, ErrConfirmAmount
	}
	if order.Status == ConfirmClosed {
		if restQty != order.RestQty {
			return ConfirmResult{}, ErrCloseConflict
		}
		return ConfirmResult{
			OrderID:   orderID,
			Status:    order.Status,
			Position:  b.position,
			Duplicate: true,
		}, nil
	}

	adjustment := restQty - order.WSQty
	b.position += adjustment
	order.RestQty = restQty
	b.used += restQty
	b.reserved -= order.Reserved
	b.available += order.Reserved - restQty
	order.Reserved = 0

	unfilled := order.Qty - restQty
	order.ReturnedDelta = unfilled
	order.Status = ConfirmClosed
	return ConfirmResult{
		OrderID:       orderID,
		Status:        ConfirmClosed,
		Position:      b.position,
		Adjustment:    adjustment,
		ReturnedDelta: unfilled,
	}, nil
}

// Order는 주문 한 건의 현재 상태를 복사해 돌려준다.
func (b *ConfirmBook) Order(orderID string) (ConfirmOrder, bool) {
	order, ok := b.orders[orderID]
	if !ok {
		return ConfirmOrder{}, false
	}
	return *order, true
}

// Snapshot은 계좌의 현재 가용·예약·사용 금액과 잠정 포지션을 돌려준다.
func (b *ConfirmBook) Snapshot() ConfirmSnapshot {
	return ConfirmSnapshot{
		Available: b.available,
		Reserved:  b.reserved,
		Used:      b.used,
		Position:  b.position,
	}
}
