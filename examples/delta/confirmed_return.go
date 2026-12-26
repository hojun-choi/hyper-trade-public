package deltaexample

import (
	"errors"
	"fmt"
	"math"
	"math/big"
)

// ConfirmedReturn은 기존 Ledger·예약 배분·캐시 FIFO 계산과 상태를 공유하지 않는
// 별도 순수 예제다. 독립적으로 확인된 누적 체결 근거만 받아, 같은 주문의 원래
// 요청량과 예약량으로 비례 반환을 다시 계산하고 직전 반환 대비 차액만 돌려준다.
// 예약 부호는 진입이면 음수, 감축이면 양수이며 반환·정정 부호는 그 반대다.
type ConfirmedReturn struct {
	initialized  bool
	requestBasis int64
	reservedAbs  int64
	reservedSign int64
	lastSeq      int64
	lastFilled   int64
	returned     int64
}

// NewConfirmedReturn은 빈 확정 반환 상태를 만든다.
func NewConfirmedReturn() *ConfirmedReturn { return &ConfirmedReturn{} }

// Returned는 마지막으로 반영한 누적 비례 반환량의 절대값을 돌려준다.
func (c *ConfirmedReturn) Returned() int64 {
	if c == nil {
		return 0
	}
	return c.returned
}

// Confirm은 정정 순번 seq와 원래 요청량 requestBasis, 부호 있는 예약량
// reservedChange, 누적 체결량 filled를 받는다.
//   - 같은 종결 정보 재확인은 반환·정정 없이 0을 돌려준다.
//   - 더 최신 정정 순번이면서 누적 근거가 다를 때만 비례 반환을 다시 계산한다.
//   - 재적용과 더 오래된 순번의 자료는 상태를 바꾸지 않고 0을 돌려준다.
//
// 돌려주는 값은 직전 반환 대비 차액을 반환 방향 부호로 나타낸 정정량이다.
func (c *ConfirmedReturn) Confirm(seq, requestBasis, reservedChange, filled int64) (int64, error) {
	if c == nil {
		return 0, errors.New("확정 반환 상태가 없습니다")
	}
	if seq <= 0 {
		return 0, fmt.Errorf("정정 순번이 올바르지 않습니다: %d", seq)
	}
	if requestBasis <= 0 {
		return 0, fmt.Errorf("원래 요청량이 올바르지 않습니다: %d", requestBasis)
	}
	if filled < 0 || filled > requestBasis {
		return 0, fmt.Errorf("누적 체결량이 요청 범위를 벗어납니다: 요청 %d 체결 %d", requestBasis, filled)
	}
	if reservedChange == 0 || reservedChange == math.MinInt64 {
		return 0, fmt.Errorf("예약량이 올바르지 않습니다: %d", reservedChange)
	}
	reservedAbs := reservedChange
	reservedSign := int64(1)
	if reservedAbs < 0 {
		reservedAbs = -reservedAbs
		reservedSign = -1
	}
	if !c.initialized {
		returned, err := proportionalConfirmedReturn(reservedAbs, requestBasis-filled, requestBasis)
		if err != nil {
			return 0, err
		}
		c.initialized = true
		c.requestBasis = requestBasis
		c.reservedAbs = reservedAbs
		c.reservedSign = reservedSign
		c.lastSeq = seq
		c.lastFilled = filled
		c.returned = returned
		return confirmedReturnSign(reservedSign, returned), nil
	}
	if requestBasis != c.requestBasis || reservedAbs != c.reservedAbs || reservedSign != c.reservedSign {
		return 0, fmt.Errorf("같은 주문의 원래 요청량·예약량과 다릅니다: 요청 %d/%d 예약 %d/%d",
			c.requestBasis, requestBasis, c.reservedAbs*c.reservedSign, reservedChange)
	}
	if seq < c.lastSeq {
		return 0, nil
	}
	if seq == c.lastSeq {
		if filled == c.lastFilled {
			return 0, nil
		}
		return 0, fmt.Errorf("같은 정정 순번 %d에 다른 누적 체결량이 있습니다: 기존 %d 새 %d",
			seq, c.lastFilled, filled)
	}
	if filled == c.lastFilled {
		// 같은 종결 정보의 최신 재확인은 반환을 유지하고 최신 순번만 남긴다.
		c.lastSeq = seq
		return 0, nil
	}
	returned, err := proportionalConfirmedReturn(c.reservedAbs, c.requestBasis-filled, c.requestBasis)
	if err != nil {
		return 0, err
	}
	delta := returned - c.returned
	c.lastSeq = seq
	c.lastFilled = filled
	c.returned = returned
	return confirmedReturnSign(c.reservedSign, delta), nil
}

func confirmedReturnSign(reservedSign, deltaReturned int64) int64 {
	if reservedSign < 0 {
		return deltaReturned
	}
	return -deltaReturned
}

func proportionalConfirmedReturn(reservedAbs, unfilled, requestBasis int64) (int64, error) {
	if reservedAbs < 0 || requestBasis <= 0 || unfilled < 0 || unfilled > requestBasis {
		return 0, errors.New("비례 반환 계산 입력이 올바르지 않습니다")
	}
	if reservedAbs == 0 || unfilled == 0 {
		return 0, nil
	}
	value := new(big.Int).Mul(big.NewInt(reservedAbs), big.NewInt(unfilled))
	value.Quo(value, big.NewInt(requestBasis))
	if !value.IsInt64() {
		return 0, errors.New("비례 반환 계산이 정수 범위를 넘습니다")
	}
	return value.Int64(), nil
}
