package deltaexample

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
)

// EventKind는 축소 장부가 다루는 사건 종류다.
type EventKind string

const (
	// KindFill은 체결 한 건의 부호 있는 수량 변화다.
	KindFill EventKind = "FILL"
	// KindAdjust는 같은 원천 주기의 누적 차이를 반영하는 부호 있는 보정이다.
	KindAdjust EventKind = "ADJUST"
	// KindReserve는 주문이 사용할 원천 수량을 예약하는 부호 있는 변화다.
	KindReserve EventKind = "RESERVE"
	// KindReturn은 확정된 미체결 몫을 예약의 원래 방향으로 돌려주는 변화다.
	KindReturn EventKind = "RETURN"
)

var (
	errOverflow      = errors.New("정수 수량 범위를 넘습니다")
	errQuantityRange = errors.New("지원하지 않는 수량 경계값입니다")
)

// Event는 장부에 한 번 적용할 사건이다. Key는 사건 식별자이고, Through는
// 계산 중 예약이 어느 시작 순번을 기준으로 했는지 확인하는 선택 표식이다.
type Event struct {
	Key        string
	Kind       EventKind
	OrderID    string
	Change     int64
	Through    int64
	HasThrough bool
}

// CumulativeAdjustEvent는 같은 원천 주기에서 이미 확인한 직전·현재 누적 수량의
// 차이를 부호 있는 ADJUST 사건 하나로 만든다. 두 누적값이 같으면 nil 사건 대신
// ok=false를 돌려준다.
func CumulativeAdjustEvent(key string, previous, current int64) (Event, bool, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return Event{}, false, errors.New("ADJUST 사건 키가 없습니다")
	}
	if previous < 0 || current < 0 {
		return Event{}, false, errors.New("누적 수량은 0 이상이어야 합니다")
	}
	change := current - previous
	if change == 0 {
		return Event{}, false, nil
	}
	return Event{Key: key, Kind: KindAdjust, Change: change}, true, nil
}

type eventRecord struct {
	kind       EventKind
	key        string
	orderID    string
	change     int64
	through    int64
	hasThrough bool
}

func (r eventRecord) same(e Event) bool {
	return r.kind == e.Kind && r.key == e.Key && r.orderID == e.OrderID &&
		r.change == e.Change && r.through == e.Through && r.hasThrough == e.HasThrough
}

type sourceLot struct {
	key    string
	unused int64 // 부호 있는 미사용 잔량. 예약 몫은 주문 기록에 따로 남는다.
}

type allocation struct {
	sourceKey string
	qty       int64 // 반환 가능한 예약 잔량의 절대값
}

type orderState struct {
	reserveSign int // RESERVE Change의 부호
	reserved    int64
	returned    int64
	closed      bool
	allocs      []allocation
}

// Book은 복사해 스냅샷으로 쓸 수 있는 축소 장부 상태다. applyEvent는 복제본만
// 바꾸고 Ledger는 성공한 후보로만 교체한다.
type Book struct {
	seq     int64
	balance int64
	sources []sourceLot
	orders  map[string]*orderState
	events  map[string]eventRecord
}

func newBook() *Book {
	return &Book{
		sources: []sourceLot{},
		orders:  map[string]*orderState{},
		events:  map[string]eventRecord{},
	}
}

func cloneBook(b *Book) *Book {
	if b == nil {
		return newBook()
	}
	out := &Book{
		seq:     b.seq,
		balance: b.balance,
		sources: append([]sourceLot(nil), b.sources...),
		orders:  make(map[string]*orderState, len(b.orders)),
		events:  make(map[string]eventRecord, len(b.events)),
	}
	for id, order := range b.orders {
		copied := *order
		copied.allocs = append([]allocation(nil), order.allocs...)
		out.orders[id] = &copied
	}
	for key, record := range b.events {
		out.events[key] = record
	}
	return out
}

// Ledger는 durable 장부와 진행 중인 계산 세션을 보관한다.
type Ledger struct {
	mu       sync.Mutex
	combined *Book
	sizing   *sizingState
}

// NewLedger는 빈 장부를 만든다.
func NewLedger() *Ledger {
	return &Ledger{combined: newBook()}
}

func (l *Ledger) ensureLocked() {
	if l.combined == nil {
		l.combined = newBook()
	}
}

// Snapshot은 활성 잔량과 durable 잔량을 보여준다. 계산 중에는 Active가 계산 시작
// 뒤 새로 도착한 몫의 합이고 Combined가 시작 잔량까지 합친 durable 값이다.
type Snapshot struct {
	Seq      int64
	Active   int64
	Combined int64
	Start    int64
	Sizing   bool
}

// Snapshot은 장부 관측값을 복사해 돌려준다.
func (l *Ledger) Snapshot() Snapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureLocked()
	snap := Snapshot{Seq: l.combined.seq, Combined: l.combined.balance}
	if l.sizing == nil {
		snap.Active = l.combined.balance
		return snap
	}
	snap.Sizing = true
	snap.Start = l.sizing.start.balance
	snap.Active = l.sizing.pending
	return snap
}

// OrderInfo는 주문별 예약·반환 누계와 종결 여부다.
type OrderInfo struct {
	Reserved int64
	Returned int64
	Closed   bool
}

// Order는 주문 기록을 복사해 돌려준다.
func (l *Ledger) Order(orderID string) (OrderInfo, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureLocked()
	order := l.combined.orders[strings.TrimSpace(orderID)]
	if order == nil {
		return OrderInfo{}, false
	}
	return OrderInfo{Reserved: order.reserved, Returned: order.returned, Closed: order.closed}, true
}

// Apply는 사건 하나를 적용한다. 이미 적용한 같은 사건이면 applied=false와 nil을
// 돌려주고 상태를 바꾸지 않는다. 같은 키의 모순 사건은 오류로 거부한다.
func (l *Ledger) Apply(e Event) (applied bool, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureLocked()
	return l.applyLocked(e)
}

func (l *Ledger) applyLocked(raw Event) (bool, error) {
	e := normalizeEvent(raw)
	if l.sizing != nil {
		if e.Kind == KindReserve {
			candidate, err := l.computeReserveCandidateLocked(e)
			if err != nil {
				return false, err
			}
			l.combined = candidate
			l.sizing = nil
			return true, nil
		}
		candidate := cloneBook(l.combined)
		applied, err := applyEvent(candidate, e)
		if err != nil || !applied {
			return applied, err
		}
		nextPending, err := checkedAdd(l.sizing.pending, e.Change)
		if err != nil {
			return false, err
		}
		l.combined = candidate
		l.sizing.pending = nextPending
		l.sizing.arrivals = append(l.sizing.arrivals, e)
		return true, nil
	}
	candidate := cloneBook(l.combined)
	applied, err := applyEvent(candidate, e)
	if err != nil || !applied {
		return applied, err
	}
	l.combined = candidate
	return true, nil
}

func normalizeEvent(e Event) Event {
	e.Key = strings.TrimSpace(e.Key)
	e.Kind = EventKind(strings.TrimSpace(string(e.Kind)))
	e.OrderID = strings.TrimSpace(e.OrderID)
	return e
}

func validateEvent(e Event) error {
	switch e.Kind {
	case KindFill, KindAdjust, KindReserve, KindReturn:
	default:
		return fmt.Errorf("알 수 없는 Delta 사건 종류입니다: %q", e.Kind)
	}
	if e.Key == "" {
		return errors.New("Delta 사건 키가 없습니다")
	}
	if (e.Kind == KindReserve || e.Kind == KindReturn) && e.OrderID == "" {
		return fmt.Errorf("%s 사건에 주문 ID가 없습니다", e.Kind)
	}
	if e.Change == math.MinInt64 {
		return errQuantityRange
	}
	if e.Kind != KindReturn && e.Change == 0 {
		return fmt.Errorf("%s Change는 0일 수 없습니다", e.Kind)
	}
	return nil
}

func applyEvent(st *Book, raw Event) (bool, error) {
	e := normalizeEvent(raw)
	if err := validateEvent(e); err != nil {
		return false, err
	}
	mapKey := string(e.Kind) + "\x00" + e.Key
	if record, ok := st.events[mapKey]; ok {
		if record.same(e) {
			return false, nil
		}
		return false, fmt.Errorf("같은 키의 Delta 사건이 모순됩니다: %s %s", e.Kind, e.Key)
	}
	if st.seq == math.MaxInt64 {
		return false, errOverflow
	}
	switch e.Kind {
	case KindFill, KindAdjust:
		remaining := netOppositeUnused(st, e.Change)
		if remaining != 0 {
			st.sources = append(st.sources, sourceLot{key: e.Key, unused: remaining})
		}
	case KindReserve:
		if err := applyReserveCore(st, e.OrderID, e.Change); err != nil {
			return false, err
		}
	case KindReturn:
		if err := applyReturnCore(st, e.OrderID, e.Change); err != nil {
			return false, err
		}
	}
	nextBalance, err := checkedAdd(st.balance, e.Change)
	if err != nil {
		return false, err
	}
	st.balance = nextBalance
	st.seq++
	st.events[mapKey] = eventRecord{
		kind: e.Kind, key: e.Key, orderID: e.OrderID, change: e.Change,
		through: e.Through, hasThrough: e.HasThrough,
	}
	return true, nil
}

// netOppositeUnused는 반대 부호 미사용 원천을 오래된 순서로 상계하고 남은
// 부호 있는 수량을 돌려준다. 반대 부호의 더 작은 크기만큼만 움직이므로 값이
// 부호를 넘지 않고, 주문에 예약된 몫은 원천 미사용 잔량에 없어 줄지 않는다.
func netOppositeUnused(st *Book, change int64) int64 {
	remaining := change
	for i := range st.sources {
		if remaining == 0 {
			break
		}
		lot := &st.sources[i]
		if lot.unused == 0 || signOf(lot.unused) == signOf(remaining) {
			continue
		}
		take := abs64(lot.unused)
		if remainingAbs := abs64(remaining); remainingAbs < take {
			take = remainingAbs
		}
		if remaining > 0 {
			lot.unused += take
			remaining -= take
		} else {
			lot.unused -= take
			remaining += take
		}
	}
	return remaining
}

func applyReserveCore(st *Book, orderID string, change int64) error {
	if change == math.MinInt64 {
		return errQuantityRange
	}
	if change == 0 || st.balance == 0 || signOf(change) == signOf(st.balance) {
		return fmt.Errorf("RESERVE 방향 또는 잔량이 올바르지 않습니다: 잔량 %d 예약 %d", st.balance, change)
	}
	need, balanceAbs := abs64(change), abs64(st.balance)
	if need > balanceAbs {
		return fmt.Errorf("RESERVE가 잔량을 넘습니다: 잔량 %d 예약 %d", st.balance, need)
	}
	changeSign := signOf(change)
	order := st.orders[orderID]
	if order == nil {
		order = &orderState{reserveSign: changeSign}
		st.orders[orderID] = order
	} else if order.closed {
		return fmt.Errorf("이미 반환한 주문에는 다시 예약할 수 없습니다: %s", orderID)
	} else if order.reserveSign != changeSign {
		return fmt.Errorf("같은 주문의 RESERVE 방향이 다릅니다: %s", orderID)
	}
	remaining := need
	for i := range st.sources {
		if remaining == 0 {
			break
		}
		lot := &st.sources[i]
		if lot.unused == 0 || signOf(lot.unused) != signOf(st.balance) {
			continue
		}
		take := abs64(lot.unused)
		if remaining < take {
			take = remaining
		}
		if st.balance > 0 {
			lot.unused -= take
		} else {
			lot.unused += take
		}
		order.allocs = append(order.allocs, allocation{sourceKey: lot.key, qty: take})
		remaining -= take
	}
	if remaining != 0 {
		return fmt.Errorf("원천 잔량이 예약 수량보다 부족합니다: 주문 %s", orderID)
	}
	nextReserved, err := checkedAdd(order.reserved, need)
	if err != nil {
		return err
	}
	order.reserved = nextReserved
	return nil
}

func applyReturnCore(st *Book, orderID string, change int64) error {
	if change == math.MinInt64 {
		return errQuantityRange
	}
	order := st.orders[orderID]
	if order == nil {
		return fmt.Errorf("RESERVE 기록이 없는 주문은 반환할 수 없습니다: %s", orderID)
	}
	if order.closed {
		return fmt.Errorf("이미 반환한 주문입니다: %s", orderID)
	}
	returned := abs64(change)
	if change != 0 && signOf(change) != -order.reserveSign {
		return fmt.Errorf("RETURN 방향이 예약의 원래 방향과 다릅니다: 주문 %s", orderID)
	}
	if returned > order.reserved-order.returned {
		return fmt.Errorf("RETURN이 예약 수량을 넘습니다: 주문 %s 예약 %d 기반환 %d 반환 %d",
			orderID, order.reserved, order.returned, returned)
	}
	if returned != 0 {
		restore := abs64(netOppositeUnused(st, change))
		for i := range order.allocs {
			if restore == 0 {
				break
			}
			chunk := &order.allocs[i]
			take := chunk.qty
			if restore < take {
				take = restore
			}
			lot := findSource(st, chunk.sourceKey)
			if lot == nil {
				return fmt.Errorf("반환 원천을 찾을 수 없습니다: %s", chunk.sourceKey)
			}
			delta := take
			if change < 0 {
				delta = -take
			}
			nextUnused, err := checkedAdd(lot.unused, delta)
			if err != nil {
				return err
			}
			lot.unused = nextUnused
			chunk.qty -= take
			restore -= take
		}
		if restore != 0 {
			return fmt.Errorf("반환 복원 수량이 주문 귀속 수량보다 큽니다: 주문 %s", orderID)
		}
	}
	nextReturned, err := checkedAdd(order.returned, returned)
	if err != nil {
		return err
	}
	order.returned = nextReturned
	// 확정 미체결 반환은 한 번에 주문을 종결한다. 남은 예약 몫은 사용 확정으로 본다.
	order.closed = true
	order.allocs = nil
	return nil
}

func findSource(st *Book, key string) *sourceLot {
	for i := range st.sources {
		if st.sources[i].key == key {
			return &st.sources[i]
		}
	}
	return nil
}

func signOf(value int64) int {
	switch {
	case value > 0:
		return 1
	case value < 0:
		return -1
	default:
		return 0
	}
}

func abs64(value int64) int64 {
	if value < 0 {
		return -value
	}
	return value
}

func checkedNeg(value int64) (int64, error) {
	if value == math.MinInt64 {
		return 0, errQuantityRange
	}
	return -value, nil
}

func checkedAdd(left, right int64) (int64, error) {
	if right > 0 && left > math.MaxInt64-right {
		return 0, errOverflow
	}
	if right < 0 && left < math.MinInt64-right {
		return 0, errOverflow
	}
	sum := left + right
	if sum == math.MinInt64 {
		return 0, errQuantityRange
	}
	return sum, nil
}
