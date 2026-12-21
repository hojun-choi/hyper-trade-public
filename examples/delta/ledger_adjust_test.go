package deltaexample

import "testing"

func TestCumulativeAdjustEventAndRetryConflict(t *testing.T) {
	// 같은 원천 주기에서 확인한 직전·현재 누적 수량의 차이를 한 건으로 만든다.
	for _, tc := range []struct {
		name           string
		previous, next int64
		wantChange     int64
		wantOK         bool
	}{
		{"증가 보정", 4, 6, 2, true},
		{"감소 보정", 6, 4, -2, true},
		{"변화 없음", 5, 5, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			event, ok, err := CumulativeAdjustEvent("ADJUST:1", tc.previous, tc.next)
			if err != nil || ok != tc.wantOK {
				t.Fatalf("보정 생성 결과=(%+v,%v,%v), want ok=%v", event, ok, err, tc.wantOK)
			}
			if ok && event.Change != tc.wantChange {
				t.Fatalf("보정 변화량=%d, want %d", event.Change, tc.wantChange)
			}
		})
	}
	if _, _, err := CumulativeAdjustEvent("ADJUST:bad", -1, 5); err == nil {
		t.Fatal("음수 누적 수량 보정이 통과했습니다")
	}
	if _, _, err := CumulativeAdjustEvent(" ", 0, 5); err == nil {
		t.Fatal("빈 키 보정이 통과했습니다")
	}

	ledger := NewLedger()
	event, ok, err := CumulativeAdjustEvent("ADJUST:1", 4, 6)
	if err != nil || !ok {
		t.Fatalf("보정 사건 생성 실패: ok=%v err=%v", ok, err)
	}
	if !mustApply(t, ledger, event) {
		t.Fatal("첫 ADJUST가 적용되지 않았습니다")
	}
	assertSnapshot(t, ledger, Snapshot{Seq: 1, Active: 2, Combined: 2})

	if applied, err := ledger.Apply(event); err != nil || applied {
		t.Fatalf("같은 ADJUST 재시도 결과=(%v,%v), want (false,nil)", applied, err)
	}
	conflict, _, err := CumulativeAdjustEvent("ADJUST:1", 4, 7)
	if err != nil {
		t.Fatalf("모순 보정 생성 실패: %v", err)
	}
	_, err = ledger.Apply(conflict)
	wantErr(t, "같은 키의 모순 ADJUST", err)
	_, err = ledger.Apply(Event{Key: "zero-adjust", Kind: KindAdjust, Change: 0})
	wantErr(t, "0 ADJUST", err)
	assertSnapshot(t, ledger, Snapshot{Seq: 1, Active: 2, Combined: 2})
}

func TestAdjustPlus10ThenFillMinus3(t *testing.T) {
	ledger := NewLedger()
	adjust, ok, err := CumulativeAdjustEvent("ADJUST:2", 0, 10)
	if err != nil || !ok {
		t.Fatalf("보정 사건 생성 실패: ok=%v err=%v", ok, err)
	}
	mustApply(t, ledger, adjust)
	assertSnapshot(t, ledger, Snapshot{Seq: 1, Active: 10, Combined: 10})

	mustFill(t, ledger, "fill-minus-3", -3)
	assertSnapshot(t, ledger, Snapshot{Seq: 2, Active: 7, Combined: 7})
}
