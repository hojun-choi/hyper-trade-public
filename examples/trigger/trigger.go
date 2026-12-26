// Package trigger는 Hyper-trade의 한 거래 주기 신호 직렬 처리 경계를 표준
// 라이브러리만으로 축소한 교육용 예제다.
//
// 누적 잔량은 +진입/-감축으로 부호 있게 적립한다. 체결(FILL), 확정된 정상
// RETURN(nonzero), REST 체결 확정은 처리를 시작하는 신호가 된다. REST 확정은
// 전량 체결처럼 반환 수량이 0이어도 한 번 재판단하며, 일반 0 수량 체결·반환은
// 신호가 되지 않는다. ADJUST·오류 반환·미전송 복원은 잔량만 적립한다. 유휴
// 상태에서 새 체결이 오면 이미 쌓인 잔량과 바로 합산해 시작하고, 계산 중 후속
// 변화는 별도 잔량으로 적립한다. 종료·반전은 누적 잔량과 별도의 판단으로
// 보존한다. 중복 제거와 실제 예약 수량 계산은 바깥에서 이미 끝났다고 가정한다.
// 입력 수량과 시각은 int64 범위 안의 작은 정수만 다룬다. 동시성, 저널, 전략,
// 실제 주문 전송은 포함하지 않는다.
package trigger

// EventKind는 이 예제가 잔량에 적립하는 사건 종류다.
type EventKind string

const (
	// KindFill은 체결로 반영되는 부호 있는 수량 변화다.
	KindFill EventKind = "FILL"
	// KindReturnNormal은 확정된 정상 미체결 반환이다. 0이 아니면 처리를 시작한다.
	KindReturnNormal EventKind = "RETURN_NORMAL"
	// KindRestConfirm은 REST 체결 확정 결과다. 반환 수량이 0인 전량 체결도
	// 한 번의 재판단 신호가 된다.
	KindRestConfirm EventKind = "REST_CONFIRM"
	// KindReturnError는 자금 부족·오류로 돌아온 수량이다. 잔량만 적립한다.
	KindReturnError EventKind = "RETURN_ERROR"
	// KindAdjust는 누적 수량 차이 보정이다. 잔량만 적립한다.
	KindAdjust EventKind = "ADJUST"
	// KindRestore는 미전송 주문의 예약분 복원이다. 잔량만 적립한다.
	KindRestore EventKind = "RESTORE"
)

// Event는 한 번 적립할 사건이다. EndsCycle은 실제 청산이나 보유 방향 반전처럼
// 거래 주기를 끝내는 관측임을 나타낸다. 이 축소 예제는 주기 키를 따로 다루지
// 않으므로 종료 뒤 도착한 일반 체결은 다음 주기 입력으로 본다.
type Event struct {
	Kind      EventKind
	Qty       int64
	AtMS      int64
	EndsCycle bool
}

// Triggers는 이 사건이 처리를 시작하는 신호인지 판단한다.
func (e Event) Triggers() bool {
	if e.Kind == KindRestConfirm {
		// 전량 체결 REST 확정은 반환 0이어도 단회 재판단 신호다.
		return true
	}
	return e.Qty != 0 && (e.Kind == KindFill || e.Kind == KindReturnNormal)
}

// endsCycle은 실제 청산이거나 보유 수량 부호가 반대가 된 반전을 주기 종료로 본다.
func endsCycle(actualFlat bool, beforeQty, signedQty int64) bool {
	return actualFlat || (beforeQty != 0 && signedQty != 0 &&
		(beforeQty < 0) != (signedQty < 0))
}

type lane struct {
	residual               int64
	triggerSeq, handledSeq uint64
	triggerMS              int64
	ending                 bool
}

func (l *lane) pending() bool { return l.triggerSeq != l.handledSeq }

func (l *lane) trigger(ms int64) {
	if !l.pending() || ms > l.triggerMS {
		l.triggerMS = ms
	}
	l.triggerSeq++
}

// 1초는 직전 처리 종료 시점에 검사하는 수신 범위다. 별도 예약을 만들지 않는다.
func recentTrigger(endMS, receivedMS int64) bool {
	return receivedMS > 0 && receivedMS <= endMS && endMS-receivedMS <= 1000
}

func (l *lane) receive(e Event) {
	l.residual += e.Qty
	// 종료·반전은 누적 잔량과 별도의 판단이다. protectedFill·returned처럼 이미 선
	// 종료를 뒤따르는 다음 주기 체결이나 오류·정상 반환이 일반 판단으로 덮지 못한다.
	if e.Kind == KindFill && e.EndsCycle {
		l.ending = true
	}
	if e.Triggers() {
		l.trigger(e.AtMS)
	}
}
