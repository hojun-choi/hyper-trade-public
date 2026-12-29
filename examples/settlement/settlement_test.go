package settlement

import "testing"

func validCoinoneDustProof() *DustProof {
	return &DustProof{
		Venue:             VenueCoinoneSpot,
		Passes:            false,
		Reason:            "BELOW_MINIMUM",
		SubQuantumNonzero: false,
	}
}

func TestCoinoneResidualImmediateFinalization(t *testing.T) {
	book := NewBook()

	// 진입 100,000원(진입 수수료 총 200원) 중 98,000원 원가분을 103,000원에 매도(매도 수수료 196원).
	// 최소 주문 조건 미달로 남은 2,000원 상당 잔량에 귀속된 진입 수수료 4원은 매도분 차감에서 제외한다.
	fact := TradeFact{
		CycleID:               "cycle-coinone-1",
		Venue:                 VenueCoinoneSpot,
		TerminalKind:          CloseResidualCarry,
		FillsAndCostsComplete: true,
		EntryQuote:            100000,
		ExitQuote:             103000,
		SoldCostQuote:         98000,
		EntryFeePoolTotal:     200,
		ExitFeeQuote:          196,
		DustProof:             validCoinoneDustProof(),
		OriginLots: []OriginLot{
			{
				ID:             "lot-dust-1",
				Status:         LotOpen,
				BasisState:     BasisKnown,
				QtyRemaining:   2,
				BasisCostQuote: 2000,
				BasisFeeQuote:  4,
			},
		},
	}

	got, err := book.Settle(fact)
	if err != nil {
		t.Fatalf("Settle 실패: %v", err)
	}
	if got.Status != StatusFinalized {
		t.Fatalf("상태=%s, 기대=%s (사유=%v)", got.Status, StatusFinalized, got.Reasons)
	}
	if !got.ResidualExcluded {
		t.Fatal("소액 잔량 분리 정산 플래그가 true여야 합니다")
	}
	if got.RealizedGrossQuote != 5000 {
		t.Fatalf("실현 총손익=%d, 기대=5000", got.RealizedGrossQuote)
	}
	if got.ConsumedEntryFeeQuote != 196 || got.ManagedEntryFeeQuote != 4 {
		t.Fatalf("진입 수수료 분배 consumed=%d managed=%d, 기대=196/4", got.ConsumedEntryFeeQuote, got.ManagedEntryFeeQuote)
	}
	if got.ConsumedEntryFeeQuote+got.ManagedEntryFeeQuote != fact.EntryFeePoolTotal {
		t.Fatalf("수수료 풀 보존식 불일치: %d + %d != %d", got.ConsumedEntryFeeQuote, got.ManagedEntryFeeQuote, fact.EntryFeePoolTotal)
	}
	// 순손익 = 5000(매도분 실현) - 196(매도분 진입수수료) - 196(매도수수료) = 4608
	if got.NetPnLQuote != 4608 {
		t.Fatalf("순손익=%d, 기대=4608", got.NetPnLQuote)
	}
	if got.StatsRecordedCount != 1 {
		t.Fatalf("통계 반영 횟수=%d, 기대=1", got.StatsRecordedCount)
	}
}

func TestCoinoneResidualSafetyBlocks(t *testing.T) {
	baseFact := func() TradeFact {
		return TradeFact{
			CycleID:               "cycle-block",
			Venue:                 VenueCoinoneSpot,
			TerminalKind:          CloseResidualCarry,
			FillsAndCostsComplete: true,
			EntryQuote:            100000,
			ExitQuote:             99000,
			SoldCostQuote:         98000,
			EntryFeePoolTotal:     200,
			ExitFeeQuote:          190,
			DustProof:             validCoinoneDustProof(),
			OriginLots: []OriginLot{
				{
					ID:             "lot-1",
					Status:         LotOpen,
					BasisState:     BasisKnown,
					QtyRemaining:   2,
					BasisCostQuote: 2000,
					BasisFeeQuote:  4,
				},
			},
		}
	}

	cases := []struct {
		name   string
		mutate func(*TradeFact)
	}{
		{
			name:   "최소 미달 증명 누락",
			mutate: func(f *TradeFact) { f.DustProof = nil },
		},
		{
			name:   "더 팔 수 있는 잔량(Passes=true)",
			mutate: func(f *TradeFact) { f.DustProof.Passes = true },
		},
		{
			name:   "양자 미만 이상치(SubQuantumNonzero)",
			mutate: func(f *TradeFact) { f.DustProof.SubQuantumNonzero = true },
		},
		{
			name:   "원가 불명(BasisUnknown)",
			mutate: func(f *TradeFact) { f.OriginLots[0].BasisState = BasisUnknown },
		},
		{
			name:   "미종결 주문 잔존",
			mutate: func(f *TradeFact) { f.HasUnresolvedOrders = true },
		},
		{
			name:   "체결·수수료 근거 불완전",
			mutate: func(f *TradeFact) { f.FillsAndCostsComplete = false },
		},
		{
			name:   "잔량 귀속 수수료가 전체 진입 수수료 풀 초과",
			mutate: func(f *TradeFact) { f.OriginLots[0].BasisFeeQuote = 250 },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			book := NewBook()
			fact := baseFact()
			tc.mutate(&fact)

			got, err := book.Settle(fact)
			if err != nil {
				t.Fatalf("Settle 오류: %v", err)
			}
			if got.Status != StatusPending {
				t.Fatalf("보류되어야 하나 상태=%s", got.Status)
			}
			if got.StatsRecordedCount != 0 {
				t.Fatalf("보류 거래는 통계에 반영되면 안 됩니다: %d", got.StatsRecordedCount)
			}
		})
	}
}

func TestBinanceFuturesBlocksResidualAndAllowsActualZero(t *testing.T) {
	book := NewBook()

	// Binance 선물은 reduceOnly 시장가로 전량 청산이 가능하므로 잔량이 있으면 반드시 보류한다.
	residual := TradeFact{
		CycleID:               "cycle-binance-residual",
		Venue:                 VenueBinanceFutures,
		TerminalKind:          CloseResidualCarry,
		FillsAndCostsComplete: true,
		EntryQuote:            50000,
		ExitQuote:             51000,
		SoldCostQuote:         49500,
		EntryFeePoolTotal:     20,
		ExitFeeQuote:          20,
		DustProof: &DustProof{
			Venue:  VenueBinanceFutures,
			Passes: false,
			Reason: "BELOW_MINIMUM",
		},
		OriginLots: []OriginLot{
			{ID: "lot-f1", Status: LotOpen, BasisState: BasisKnown, QtyRemaining: 1},
		},
	}
	gotPending, err := book.Settle(residual)
	if err != nil {
		t.Fatalf("Settle 오류: %v", err)
	}
	if gotPending.Status != StatusPending || gotPending.StatsRecordedCount != 0 {
		t.Fatalf("선물 미청산 잔량은 보류되어야 합니다: %+v", gotPending)
	}

	// 실제 포지션 0으로 종결된 선물 거래는 펀딩비까지 반영해 즉시 확정한다.
	actualZero := TradeFact{
		CycleID:               "cycle-binance-zero",
		Venue:                 VenueBinanceFutures,
		TerminalKind:          CloseActualZero,
		FillsAndCostsComplete: true,
		EntryQuote:            50000,
		ExitQuote:             52000,
		SoldCostQuote:         50000,
		EntryFeePoolTotal:     20,
		ExitFeeQuote:          20,
		FundingCostQuote:      15,
	}
	gotFinal, err := book.Settle(actualZero)
	if err != nil {
		t.Fatalf("Settle 오류: %v", err)
	}
	if gotFinal.Status != StatusFinalized || gotFinal.NetPnLQuote != 1945 || gotFinal.StatsRecordedCount != 1 {
		t.Fatalf("선물 전량 청산 정산 불일치: %+v", gotFinal)
	}
}

func TestFinalizedTradeIdempotentAndImmutableOnLaterDustSale(t *testing.T) {
	book := NewBook()
	fact := TradeFact{
		CycleID:               "cycle-idempotent",
		Venue:                 VenueCoinoneSpot,
		TerminalKind:          CloseResidualCarry,
		FillsAndCostsComplete: true,
		EntryQuote:            100000,
		ExitQuote:             102000,
		SoldCostQuote:         98000,
		EntryFeePoolTotal:     100,
		ExitFeeQuote:          98,
		DustProof:             validCoinoneDustProof(),
		OriginLots: []OriginLot{
			{ID: "lot-1", Status: LotOpen, BasisState: BasisKnown, QtyRemaining: 2, BasisCostQuote: 2000, BasisFeeQuote: 2},
		},
	}

	first, err := book.Settle(fact)
	if err != nil || first.Status != StatusFinalized {
		t.Fatalf("최초 확정 실패: %+v, err=%v", first, err)
	}

	// 재실행해도 통계가 2로 늘어나지 않고 손익도 동일해야 한다.
	fact.ExitQuote = 999999
	second, err := book.Settle(fact)
	if err != nil {
		t.Fatalf("재실행 오류: %v", err)
	}
	if second.NetPnLQuote != first.NetPnLQuote || second.StatsRecordedCount != 1 {
		t.Fatalf("재실행 불변성 위반: first=%+v second=%+v", first, second)
	}

	// 추후 남은 소액 잔량이 별도로 매도되어도 원래 거래의 확정 손익은 변하지 않는다.
	afterDustSale, ok := book.RecordLaterDustSale(fact.CycleID, 2500)
	if !ok || afterDustSale.NetPnLQuote != first.NetPnLQuote || afterDustSale.StatsRecordedCount != 1 {
		t.Fatalf("후속 잔량 매도 후 원래 거래 손익 변경됨: %+v", afterDustSale)
	}
}
