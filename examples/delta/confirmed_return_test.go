package deltaexample

import "testing"

func assertConfirmedReturn(t *testing.T, c *ConfirmedReturn, seq, basis, reservedChange, filled, wantCorrection, wantReturned int64) {
	t.Helper()
	got, err := c.Confirm(seq, basis, reservedChange, filled)
	if err != nil {
		t.Fatalf("확정 반환 실패(seq=%d filled=%d): %v", seq, filled, err)
	}
	if got != wantCorrection || c.Returned() != wantReturned {
		t.Fatalf("확정 반환 결과(seq=%d filled=%d)=(정정 %d, 반환 %d), want (%d, %d)",
			seq, filled, got, c.Returned(), wantCorrection, wantReturned)
	}
}

func TestConfirmedReturnEntryCorrectionAndStaleData(t *testing.T) {
	c := NewConfirmedReturn()
	// 100 주문에서 40 체결: 미체결 60을 진입(+) 방향으로 +60 반환한다.
	assertConfirmedReturn(t, c, 1, 100, -100, 40, 60, 60)
	// 같은 종결 정보 재확인은 기존 반환을 보존한다.
	assertConfirmedReturn(t, c, 1, 100, -100, 40, 0, 60)

	// 더 최신 정정 순번으로 누적 체결 50이 확인되면 반환 60→50, 차액 −10만 보정한다.
	assertConfirmedReturn(t, c, 2, 100, -100, 50, -10, 50)
	// 같은 정정 재적용은 무변경이다.
	assertConfirmedReturn(t, c, 2, 100, -100, 50, 0, 50)
	// 한 단계 전 자료(체결 40, 순번 1) 재도착도 무변경이다.
	assertConfirmedReturn(t, c, 1, 100, -100, 40, 0, 50)

	// 같은 종결 정보의 최신 재확인도 반환을 바꾸지 않는다.
	assertConfirmedReturn(t, c, 3, 100, -100, 50, 0, 50)
	// 그보다 오래된 순번의 자료는 다른 내용이어도 무변경이다.
	assertConfirmedReturn(t, c, 2, 100, -100, 40, 0, 50)

	// 다음 정정 순번에서 누적 체결 60이 확인되면 반환 50→40, 차액 −10만 보정한다.
	assertConfirmedReturn(t, c, 4, 100, -100, 60, -10, 40)
}

func TestConfirmedReturnReductionSign(t *testing.T) {
	c := NewConfirmedReturn()
	// 감축 주문은 예약 부호가 양수이고 반환·정정 부호는 반대인 음수·양수다.
	assertConfirmedReturn(t, c, 1, 100, 100, 40, -60, 60)
	assertConfirmedReturn(t, c, 2, 100, 100, 50, 10, 50)
	assertConfirmedReturn(t, c, 1, 100, 100, 40, 0, 50)
}

func TestConfirmedReturnUsesOriginalBasisAndReserved(t *testing.T) {
	c := NewConfirmedReturn()
	// 요청량 4 중 3 체결, 예약량 40이면 반환은 40*1/4=10이다.
	assertConfirmedReturn(t, c, 1, 4, -40, 3, 10, 10)
	// 체결 2가 확인되면 반환은 40*2/4=20, 차액 +10이다.
	assertConfirmedReturn(t, c, 2, 4, -40, 2, 10, 20)
}

func TestConfirmedReturnRejectsInvalidAndMismatchedEvidence(t *testing.T) {
	c := NewConfirmedReturn()
	for _, tc := range []struct {
		name                               string
		seq, basis, reservedChange, filled int64
	}{
		{"정정 순번 0", 0, 100, -100, 40},
		{"원래 요청량 0", 1, 0, -100, 40},
		{"음수 체결", 1, 100, -100, -1},
		{"체결 초과", 1, 100, -100, 101},
		{"예약량 0", 1, 100, 0, 40},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := c.Confirm(tc.seq, tc.basis, tc.reservedChange, tc.filled); err == nil {
				t.Fatal("잘못된 입력이 거부되지 않았습니다")
			}
		})
	}

	assertConfirmedReturn(t, c, 1, 100, -100, 40, 60, 60)
	if _, err := c.Confirm(2, 100, 100, 50); err == nil {
		t.Fatal("같은 주문의 예약 방향 변경이 거부되지 않았습니다")
	}
	if _, err := c.Confirm(2, 80, -100, 50); err == nil {
		t.Fatal("같은 주문의 원래 요청량 변경이 거부되지 않았습니다")
	}
	if _, err := c.Confirm(1, 100, -100, 50); err == nil {
		t.Fatal("같은 정정 순번의 다른 누적 근거가 거부되지 않았습니다")
	}
	if c.Returned() != 60 {
		t.Fatalf("거부 뒤 반환=%d, want 60", c.Returned())
	}
}
