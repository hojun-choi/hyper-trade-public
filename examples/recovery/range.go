package recovery

import (
	"errors"
	"fmt"
)

// ErrPositionInput은 기동 복구 수량 대조 입력이 올바르지 않은 경우다.
var ErrPositionInput = errors.New("recovery: 수량 대조 입력이 올바르지 않습니다")

// ExchangeFill은 원천 주기 조회 범위에서 확인한 우리 계좌·거래 주문의 거래소 체결이다.
// Qty는 그 체결이 우리 관리 수량에 주는 부호 있는 변화(매수 +, 매도 -)다.
// 원천 추적지갑의 포지션 수량을 그대로 옮긴 값이 아니다.
type ExchangeFill struct {
	FillID    string
	AccountID string
	TradeID   string
	OrderID   string
	TimeMS    int64
	Qty       int64
}

// FillPage는 원천 주기 시작부터 조회한 거래소 체결 구간이다.
type FillPage struct {
	Fills    []ExchangeFill
	Complete bool
}

// PositionAction은 수량 대조 결과의 다음 동작이다.
// 종료 동작은 목표 수량만 반환하며 실제 청산 여부는 판단하지 않는다.
type PositionAction string

const (
	PositionSkipHistory PositionAction = "SKIP_HISTORY"
	PositionReconciled  PositionAction = "RECONCILED"
	PositionHold        PositionAction = "HOLD"
	PositionExitFirst   PositionAction = "EXIT_FIRST"
)

// PositionRequest는 현재 REST 수량과 수동 복구·종료 요청이다.
type PositionRequest struct {
	RESTQty int64
	Manual  bool
	Exit    bool
}

// PositionOutcome은 수량 대조의 판단 결과다.
// Action이 PositionExitFirst이면 종료 목표만 반환하고 청산 여부는 별도 흐름에 맡긴다.
type PositionOutcome struct {
	Action        PositionAction
	TargetQty     int64
	CorrectedQty  int64
	HistoryFromMS int64
	Reason        string
}

// Position은 한 계좌·거래의 저장 관리 수량과 이미 반영한 거래소 체결을 보관한다.
type Position struct {
	accountID     string
	tradeID       string
	storedQty     int64
	sourceStartMS int64
	applied       map[string]int64
}

// NewPosition은 계좌·거래 식별자, 저장 수량, 원천 주기 시작 시각과 반영한 체결을 받는다.
// applied는 이미 반영한 거래소 체결 ID별 수량이다.
func NewPosition(accountID, tradeID string, storedQty, sourceStartMS int64, applied map[string]int64) (*Position, error) {
	if accountID == "" || tradeID == "" || sourceStartMS <= 0 {
		return nil, fmt.Errorf("%w: 계좌·거래 식별자와 원천 주기 시작 시각이 필요합니다", ErrPositionInput)
	}
	position := &Position{
		accountID:     accountID,
		tradeID:       tradeID,
		storedQty:     storedQty,
		sourceStartMS: sourceStartMS,
		applied:       make(map[string]int64, len(applied)),
	}
	for id, qty := range applied {
		if id == "" {
			return nil, fmt.Errorf("%w: 반영 체결 식별자가 비었습니다", ErrPositionInput)
		}
		position.applied[id] = qty
	}
	return position, nil
}

// StoredQty는 현재 저장된 관리 수량을 돌려준다.
func (p *Position) StoredQty() int64 {
	return p.storedQty
}

// Reconcile은 저장 관리 수량을 현재 REST 수량과 대조한다.
//
// 종료 요청이 있으면 가장 먼저 목표 수량 0만 반환한다. 실제 청산과 주문 해소는 별도다.
// 자동 처리에서 저장 수량이 REST 수량과 같으면 이력을 생략한다. 수동이거나 수량이
// 다르면 원천 주기 시작 시각부터 이력을 조회해, 같은 계좌·거래의 주문에 귀속된 거래소
// 체결만 반영한다. 다른 계좌·거래나 원천 주기 시작 전 체결은 관리 수량에 쓰지 않는다.
// 같은 체결 ID의 수량이 기존 반영값이나 같은 응답 안의 다른 값과 다르면 모순으로 보류한다.
// 이력 근거가 부족하거나 남은 차이를 설명하지 못해도 상태를 바꾸지 않고 보류한다.
func (p *Position) Reconcile(req PositionRequest, history func(int64) (FillPage, error)) PositionOutcome {
	if req.Exit {
		return PositionOutcome{
			Action:    PositionExitFirst,
			TargetQty: 0,
			Reason:    "종료 목표 0만 반환합니다. 실제 청산 여부는 별도 흐름입니다",
		}
	}
	if !req.Manual && req.RESTQty == p.storedQty {
		return PositionOutcome{Action: PositionSkipHistory, TargetQty: p.storedQty}
	}
	if history == nil {
		return PositionOutcome{Action: PositionHold, Reason: "원천 이력을 조회할 수 없습니다"}
	}

	page, err := history(p.sourceStartMS)
	if err != nil {
		return PositionOutcome{
			Action:        PositionHold,
			HistoryFromMS: p.sourceStartMS,
			Reason:        "원천 이력 조회가 실패했습니다",
		}
	}
	if !page.Complete {
		return PositionOutcome{
			Action:        PositionHold,
			HistoryFromMS: p.sourceStartMS,
			Reason:        "원천 이력 범위가 불완전합니다",
		}
	}

	seen := make(map[string]int64)
	pending := make([]ExchangeFill, 0)
	missing := int64(0)
	for _, fill := range page.Fills {
		if fill.AccountID != p.accountID || fill.TradeID != p.tradeID {
			continue
		}
		if fill.TimeMS < p.sourceStartMS {
			continue
		}
		if fill.FillID == "" || fill.OrderID == "" {
			return PositionOutcome{
				Action:        PositionHold,
				HistoryFromMS: p.sourceStartMS,
				Reason:        "계좌·거래 주문에 귀속된 체결 식별자가 필요합니다",
			}
		}
		if qty, ok := p.applied[fill.FillID]; ok {
			if qty != fill.Qty {
				return PositionOutcome{
					Action:        PositionHold,
					HistoryFromMS: p.sourceStartMS,
					Reason:        "같은 체결 식별자의 기존 수량과 다릅니다",
				}
			}
			continue
		}
		if qty, ok := seen[fill.FillID]; ok {
			if qty != fill.Qty {
				return PositionOutcome{
					Action:        PositionHold,
					HistoryFromMS: p.sourceStartMS,
					Reason:        "같은 체결 식별자의 수량이 서로 다릅니다",
				}
			}
			continue
		}
		seen[fill.FillID] = fill.Qty
		pending = append(pending, fill)
		missing += fill.Qty
	}

	if p.storedQty+missing != req.RESTQty {
		return PositionOutcome{
			Action:        PositionHold,
			HistoryFromMS: p.sourceStartMS,
			Reason:        "귀속된 거래소 체결만으로 현재 수량 차이를 설명할 수 없습니다",
		}
	}
	for _, fill := range pending {
		p.applied[fill.FillID] = fill.Qty
	}
	p.storedQty += missing
	return PositionOutcome{
		Action:        PositionReconciled,
		TargetQty:     p.storedQty,
		CorrectedQty:  missing,
		HistoryFromMS: p.sourceStartMS,
	}
}
