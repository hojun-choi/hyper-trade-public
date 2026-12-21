package deltaexample

import (
	"errors"
	"fmt"
	"math/big"
	"strings"
)

// ConfirmUnfilled은 확정 종결된 주문의 요청 기준량과 체결량으로 미체결 비율을
// 계산하고, 그 비율만큼 예약분을 원래 예약 방향으로 반환한다.
// 같은 주문·같은 반환 사건을 다시 확정하면 추가 반영 없이 같은 반환량을
// 돌려주고, 다른 반환량이면 모순으로 거부한다.
func (l *Ledger) ConfirmUnfilled(orderID string, requestBasis, filled int64) (int64, error) {
	orderID = strings.TrimSpace(orderID)
	if orderID == "" {
		return 0, errors.New("반환할 주문 ID가 없습니다")
	}
	if requestBasis <= 0 {
		return 0, fmt.Errorf("요청 기준 수량이 올바르지 않습니다: %d", requestBasis)
	}
	if filled < 0 || filled > requestBasis {
		return 0, fmt.Errorf("확정 체결 수량이 요청 범위를 벗어납니다: 요청 %d 체결 %d", requestBasis, filled)
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureLocked()
	order := l.combined.orders[orderID]
	if order == nil {
		return 0, fmt.Errorf("RESERVE 기록이 없는 주문입니다: %s", orderID)
	}
	unfilled := requestBasis - filled
	returned, err := proportionalReturn(order.reserved, unfilled, requestBasis)
	if err != nil {
		return 0, err
	}
	change := int64(0)
	if returned != 0 {
		if -order.reserveSign > 0 {
			change = returned
		} else {
			negated, err := checkedNeg(returned)
			if err != nil {
				return 0, err
			}
			change = negated
		}
	}
	e := Event{Key: orderID, Kind: KindReturn, OrderID: orderID, Change: change}
	if _, err := l.applyLocked(e); err != nil {
		return 0, err
	}
	return returned, nil
}

// proportionalReturn은 예약분 * 미체결량 / 기준량을 내림해 계산한다.
// 큰 정수 곱셈에서 int64가 암묵적으로 넘치지 않도록 math/big를 사용한다.
func proportionalReturn(reserved, unfilled, basis int64) (int64, error) {
	if reserved < 0 {
		return 0, fmt.Errorf("예약 수량이 음수입니다: %d", reserved)
	}
	if basis <= 0 {
		return 0, fmt.Errorf("기준 수량이 0 이하입니다: %d", basis)
	}
	if unfilled < 0 || unfilled > basis {
		return 0, fmt.Errorf("미체결 수량이 기준 범위를 벗어납니다: 기준 %d 미체결 %d", basis, unfilled)
	}
	if reserved == 0 || unfilled == 0 {
		return 0, nil
	}
	value := new(big.Int).Mul(big.NewInt(reserved), big.NewInt(unfilled))
	value.Quo(value, big.NewInt(basis))
	if !value.IsInt64() {
		return 0, errOverflow
	}
	return value.Int64(), nil
}
