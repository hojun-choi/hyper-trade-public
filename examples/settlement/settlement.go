package settlement

import (
	"errors"
	"fmt"
)

// Venue는 정산 규칙이 갈리는 실행 거래소 구분이다.
type Venue string

const (
	VenueCoinoneSpot    Venue = "COINONE_SPOT"
	VenueBinanceFutures Venue = "BINANCE_FUTURES"
)

// CloseTerminalKind는 운영 종료 시점의 최종 수량 상태다.
type CloseTerminalKind string

const (
	CloseActualZero    CloseTerminalKind = "ACTUAL_ZERO"
	CloseResidualCarry CloseTerminalKind = "RESIDUAL_CARRY"
)

// LotStatus는 원가 lot의 소진 상태다.
type LotStatus string

const (
	LotOpen LotStatus = "OPEN"
	LotSold LotStatus = "SOLD"
)

// BasisState는 lot 원가 근거의 확정 여부다.
type BasisState string

const (
	BasisKnown   BasisState = "KNOWN"
	BasisUnknown BasisState = "UNKNOWN"
)

// DecisionStatus는 최종 정산 판정 결과다.
type DecisionStatus string

const (
	StatusFinalized DecisionStatus = "FINALIZED"
	StatusPending   DecisionStatus = "PENDING"
)

// DustProof는 거래소 최소 주문 조건 미달로 API 단독 청산이 불가능함을 증명하는 근거다.
// SubQuantumNonzero는 거래소 최소 수량 단위 미만 이상치 여부를 나타낸다.
type DustProof struct {
	Venue             Venue
	Passes            bool
	Reason            string
	SubQuantumNonzero bool
}

// OriginLot은 해당 거래 주기에서 생성된 원가 lot이다.
type OriginLot struct {
	ID             string
	Status         LotStatus
	BasisState     BasisState
	QtyRemaining   int64
	BasisCostQuote int64
	BasisFeeQuote  int64
}

// TradeFact는 운영 종료 뒤 최종 정산 판단에 입력되는 캐시 정본 스냅샷이다.
type TradeFact struct {
	CycleID               string
	Venue                 Venue
	TerminalKind          CloseTerminalKind
	HasUnresolvedOrders   bool
	FillsAndCostsComplete bool
	EntryQuote            int64
	ExitQuote             int64
	SoldCostQuote         int64
	EntryFeePoolTotal     int64
	ExitFeeQuote          int64
	FundingCostQuote      int64
	DustProof             *DustProof
	OriginLots            []OriginLot
}

// SettlementResult는 최종 정산 판정 및 확정 손익 결과다.
type SettlementResult struct {
	CycleID               string
	Status                DecisionStatus
	Reasons               []string
	RealizedGrossQuote    int64
	ConsumedEntryFeeQuote int64
	ManagedEntryFeeQuote  int64
	NetPnLQuote           int64
	ResidualExcluded      bool
	StatsRecordedCount    int
}

// Book은 거래 주기별 최종 정산 확정 상태와 완료 통계 반영 횟수를 관리한다.
type Book struct {
	finalized  map[string]SettlementResult
	statsCount map[string]int
}

// NewBook은 빈 정산 장부를 생성한다.
func NewBook() *Book {
	return &Book{
		finalized:  make(map[string]SettlementResult),
		statsCount: make(map[string]int),
	}
}

// Settle은 거래소별 잔량 규칙과 근거 완비 여부를 검사해 최종 정산을 확정하거나 보류한다.
// 이미 최종 정산된 거래는 입력이 바뀌더라도 최초 확정 결과를 그대로 반환한다.
func (b *Book) Settle(fact TradeFact) (SettlementResult, error) {
	if fact.CycleID == "" {
		return SettlementResult{}, errors.New("settlement: cycle ID가 비어 있습니다")
	}
	if fact.Venue != VenueCoinoneSpot && fact.Venue != VenueBinanceFutures {
		return SettlementResult{}, fmt.Errorf("settlement: 알 수 없는 거래소입니다: %q", fact.Venue)
	}
	if existing, ok := b.finalized[fact.CycleID]; ok {
		existing.StatsRecordedCount = b.statsCount[fact.CycleID]
		return existing, nil
	}

	reasons := make([]string, 0)
	if fact.HasUnresolvedOrders {
		reasons = append(reasons, "UNRESOLVED_ORDER_REMAINS")
	}
	if !fact.FillsAndCostsComplete {
		reasons = append(reasons, "INCOMPLETE_FILL_OR_COST")
	}
	if fact.EntryQuote <= 0 {
		reasons = append(reasons, "ZERO_FILL_EXCLUDED")
	}

	coinoneDustImmediate := isCoinoneResidualImmediateEligible(fact)

	if fact.Venue == VenueBinanceFutures {
		if fact.TerminalKind != CloseActualZero {
			reasons = append(reasons, "FUTURES_RESIDUAL_BLOCKED")
		}
		if hasOpenPositiveLot(fact.OriginLots) {
			reasons = append(reasons, "FUTURES_OPEN_LOT_REMAINS")
		}
	}

	for _, lot := range fact.OriginLots {
		if lot.Status != LotSold && lot.BasisState != BasisKnown {
			reasons = append(reasons, "UNKNOWN_BASIS_LOT")
		}
		if lot.Status == LotOpen && lot.QtyRemaining > 0 && !coinoneDustImmediate {
			reasons = append(reasons, "OPEN_LOT_REMAINS")
		}
	}

	if fact.Venue == VenueCoinoneSpot && fact.TerminalKind == CloseResidualCarry && !coinoneDustImmediate {
		reasons = append(reasons, "INVALID_COINONE_DUST_PROOF")
	}

	// 미매도 소액 잔량에 귀속된 진입 수수료는 매도분 차감 대상에서 제외해 풀 보존식을 유지한다.
	managedEntryFee := int64(0)
	if coinoneDustImmediate {
		for _, lot := range fact.OriginLots {
			if lot.BasisFeeQuote < 0 {
				reasons = append(reasons, "NEGATIVE_LOT_BASIS_FEE")
				break
			}
			managedEntryFee += lot.BasisFeeQuote
		}
		if managedEntryFee > fact.EntryFeePoolTotal {
			reasons = append(reasons, "FEE_POOL_EXCEEDED")
		}
	}

	if len(reasons) > 0 {
		return SettlementResult{
			CycleID:            fact.CycleID,
			Status:             StatusPending,
			Reasons:            dedupeReasons(reasons),
			StatsRecordedCount: b.statsCount[fact.CycleID],
		}, nil
	}

	consumedEntryFee := fact.EntryFeePoolTotal - managedEntryFee
	realizedGross := fact.ExitQuote - fact.SoldCostQuote
	netPnL := realizedGross - consumedEntryFee - fact.ExitFeeQuote - fact.FundingCostQuote

	b.statsCount[fact.CycleID] = 1
	res := SettlementResult{
		CycleID:               fact.CycleID,
		Status:                StatusFinalized,
		RealizedGrossQuote:    realizedGross,
		ConsumedEntryFeeQuote: consumedEntryFee,
		ManagedEntryFeeQuote:  managedEntryFee,
		NetPnLQuote:           netPnL,
		ResidualExcluded:      coinoneDustImmediate,
		StatsRecordedCount:    b.statsCount[fact.CycleID],
	}
	b.finalized[fact.CycleID] = res
	return res, nil
}

// RecordLaterDustSale은 정산 확정 이후 남은 소액 잔량이 별도로 매도되는 상황을 모사한다.
// Coinone 소액 잔량 즉시 정산 규칙상 원래 거래의 확정 손익과 통계는 변하지 않는다.
func (b *Book) RecordLaterDustSale(cycleID string, _ int64) (SettlementResult, bool) {
	existing, ok := b.finalized[cycleID]
	if !ok {
		return SettlementResult{}, false
	}
	existing.StatsRecordedCount = b.statsCount[cycleID]
	return existing, true
}

func isCoinoneResidualImmediateEligible(fact TradeFact) bool {
	if fact.Venue != VenueCoinoneSpot || fact.TerminalKind != CloseResidualCarry {
		return false
	}
	if !hasValidCoinoneDustProof(fact.DustProof) {
		return false
	}
	if len(fact.OriginLots) == 0 {
		return false
	}
	for _, lot := range fact.OriginLots {
		if lot.Status != LotOpen || lot.BasisState != BasisKnown || lot.QtyRemaining <= 0 {
			return false
		}
	}
	return true
}

func hasValidCoinoneDustProof(proof *DustProof) bool {
	if proof == nil {
		return false
	}
	return proof.Venue == VenueCoinoneSpot &&
		!proof.Passes &&
		proof.Reason == "BELOW_MINIMUM" &&
		!proof.SubQuantumNonzero
}

func hasOpenPositiveLot(lots []OriginLot) bool {
	for _, lot := range lots {
		if lot.Status == LotOpen && lot.QtyRemaining > 0 {
			return true
		}
	}
	return false
}

func dedupeReasons(reasons []string) []string {
	seen := make(map[string]struct{}, len(reasons))
	out := make([]string, 0, len(reasons))
	for _, r := range reasons {
		if _, ok := seen[r]; ok {
			continue
		}
		seen[r] = struct{}{}
		out = append(out, r)
	}
	return out
}
