package trigger

// Dispatcher는 한 거래 주기의 신호를 직렬로 처리하는 순수 상태 기계다.
// 계산 중에는 새 사건을 잔량에만 적립하고, 계산이 끝나면 직전 1000ms 안의
// 미처리 신호(또는 종료·반전)를 누적 잔량 한 번으로 판단한다.
type Dispatcher struct {
	l        lane
	busy     bool
	held     bool
	reserved int64
}

// NewDispatcher는 빈 직렬 처리 상태를 만든다.
func NewDispatcher() *Dispatcher { return &Dispatcher{} }

// Busy는 현재 계산이 진행 중인지 돌려준다.
func (d *Dispatcher) Busy() bool { return d.busy }

// Pending은 아직 판단하지 않은 신호가 있는지 돌려준다.
func (d *Dispatcher) Pending() bool { return d.l.pending() }

// Residual은 아직 계산에 예약되지 않은 누적 잔량이다.
func (d *Dispatcher) Residual() int64 { return d.l.residual }

// Reserved는 진행 중인 계산이 예약으로 떼어 간 순량이다. 일반 판단은 순량이
// 0이어도 진입할 수 있으며, 진입은 판단 시작이고 실제 주문 발송 여부는 이 예제
// 밖의 판단이다.
func (d *Dispatcher) Reserved() int64 { return d.reserved }

// Ending은 아직 판단하지 않은 종료·반전 관측이 있는지 돌려준다. 누적 잔량과
// 별도의 상태이며, 한 번 서면 처리 시작 전까지 일반 사건이 덮지 못한다.
func (d *Dispatcher) Ending() bool { return d.l.ending }

// Receive는 사건을 누적 잔량에 적립한다. 유휴 상태에서 신호가 되는 사건이
// 도착하면 현재 누적 잔량을 예약하고 계산을 시작한다.
func (d *Dispatcher) Receive(e Event) bool {
	d.l.receive(e)
	if d.busy || d.held || !d.l.pending() {
		return false
	}
	return d.start()
}

// BeginRecovery는 복구 준비가 끝날 때까지 새 계산 시작을 보류한다. 보류 중에도
// 사건 적립은 계속하지만 복구 시작 자체가 신호를 만들지는 않는다.
func (d *Dispatcher) BeginRecovery() {
	d.held = true
}

// Complete는 진행 중인 계산을 끝낸다. 송신 성공이면 예약분은 차감되고,
// 미전송이면 예약분을 잔량으로 복원한다. 복원 자체는 신호가 아니다.
func (d *Dispatcher) Complete(sent bool, endMS int64) bool {
	if !d.busy {
		return false
	}
	if !sent {
		d.l.residual += d.reserved
	}
	d.busy = false
	d.reserved = 0
	return d.next(endMS)
}

// ResumeRecovery는 복구 완료 뒤 남아 있는 미처리 신호를 이어 간다. 복구 자체는
// 새 신호를 만들지 않으며, 오래된 미처리 신호는 잔량을 보존한 채 버린다.
func (d *Dispatcher) ResumeRecovery(endMS int64) bool {
	d.held = false
	return d.next(endMS)
}

func (d *Dispatcher) start() bool {
	if d.busy || d.held || !d.l.pending() {
		return false
	}
	d.busy = true
	d.l.handledSeq = d.l.triggerSeq
	d.reserved = d.l.residual
	d.l.residual = 0
	d.l.ending = false
	return true
}

func (d *Dispatcher) next(endMS int64) bool {
	if d.busy || d.held || !d.l.pending() {
		return false
	}
	if !d.l.ending && !recentTrigger(endMS, d.l.triggerMS) {
		d.l.handledSeq = d.l.triggerSeq
		return false
	}
	// 일반 판단은 순량이 0이어도 한 번 진입한다. 여기서 진입은 누적 잔량을
	// 예약하고 계산을 시작하는 것이며, 실제 주문 발송 여부와 수량은 이 예제
	// 밖의 판단이다. 순량 0을 진입 생략 사유로 쓰지 않는다.
	return d.start()
}
