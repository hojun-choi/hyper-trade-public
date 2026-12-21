package execution

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

var (
	// ErrInvalidRequest는 축소 예제가 요구하는 주문 필드가 빠졌거나 잘못된 경우다.
	ErrInvalidRequest = errors.New("execution: 잘못된 주문 요청")
	// ErrRequestConflict는 같은 client order ID에 다른 요청 내용이 들어온 경우다.
	ErrRequestConflict = errors.New("execution: 같은 client order ID의 요청 내용이 다름")
	// ErrOrderNotFound는 확인할 주문 기록이 없는 경우다.
	ErrOrderNotFound = errors.New("execution: 주문 기록 없음")
)

// Side는 축소 예제의 주문·체결 방향이다.
type Side string

const (
	SideBuy  Side = "BUY"
	SideSell Side = "SELL"
)

// Request는 거래소에 보내는 주문 한 건이다.
// 제품의 주문 유형·계정·자금 예약 필드는 생략한 축소 표현이다.
type Request struct {
	ClientOrderID string
	Symbol        string
	Side          Side
	Price         int64
	Qty           int64
}

func (r Request) validate() error {
	if r.ClientOrderID == "" || r.Symbol == "" || (r.Side != SideBuy && r.Side != SideSell) || r.Price <= 0 || r.Qty <= 0 {
		return fmt.Errorf("%w: clientOrderID, symbol, side, price, qty를 확인해야 합니다", ErrInvalidRequest)
	}
	return nil
}

// State는 주문 결과에 대한 이 예제의 단순한 상태다.
// 제품은 접수·부분 체결·취소 등 더 세분화된 상태를 사용한다.
type State string

const (
	// StateUnknown은 전송했거나 전송됐을 수 있으나 결과를 확인하지 못한 상태다.
	StateUnknown State = "UNKNOWN"
	// StateConfirmed는 거래소 응답이나 같은 식별자 조회로 주문 존재를 확인한 상태다.
	StateConfirmed State = "CONFIRMED"
	// StateRejected는 거래소가 주문을 명시적으로 거절한 상태다.
	StateRejected State = "REJECTED"
)

// Result는 주문 한 건의 현재 확인 결과다.
type Result struct {
	ClientOrderID string
	State         State
	VenueOrderID  string
}

// PlaceResponse는 주문 전송 응답의 축소 표현이다.
// Status는 "ACCEPTED", "FILLED", "REJECTED" 중 하나로 가정한다.
type PlaceResponse struct {
	Status       string
	VenueOrderID string
}

// LookupResult는 같은 client order ID로 주문을 조회한 결과다.
type LookupResult struct {
	Found        bool
	Status       string
	VenueOrderID string
}

// Venue는 축소 예제가 의존하는 거래소 경계다.
// 제품의 거래소 어댑터와 달리 인증·서명·재시도 정책은 포함하지 않는다.
type Venue interface {
	Place(ctx context.Context, req Request) (PlaceResponse, error)
	Lookup(ctx context.Context, clientOrderID string) (LookupResult, error)
}

type orderRecord struct {
	req         Request
	result      Result
	dispatching bool
}

// Executor는 같은 요청의 중복 전송을 막고 응답 미상 주문을 식별자 조회로만 확인한다.
type Executor struct {
	venue  Venue
	mu     sync.Mutex
	orders map[string]*orderRecord
}

// NewExecutor는 비어 있는 실행기를 만든다.
func NewExecutor(venue Venue) *Executor {
	return &Executor{venue: venue, orders: make(map[string]*orderRecord)}
}

// Submit은 주문을 한 번만 전송한다.
//
// 같은 client order ID와 같은 요청이 다시 들어오면 거래소를 호출하지 않고 현재 결과를
// 돌려준다. 진행 중이거나 결과가 UNKNOWN이어도 재전송하지 않는다. 내용이 다르면
// ErrRequestConflict로 거부한다.
func (e *Executor) Submit(ctx context.Context, req Request) (Result, error) {
	if err := req.validate(); err != nil {
		return Result{}, err
	}

	e.mu.Lock()
	if existing, ok := e.orders[req.ClientOrderID]; ok {
		if existing.req != req {
			e.mu.Unlock()
			return Result{}, fmt.Errorf("%w: %s", ErrRequestConflict, req.ClientOrderID)
		}
		result := existing.result
		e.mu.Unlock()
		return result, nil
	}
	record := &orderRecord{
		req: req,
		// 거래소 호출 전에 미상 주문으로 먼저 등록해 동시에 들어온 중복 요청도 전송하지 않는다.
		result:      Result{ClientOrderID: req.ClientOrderID, State: StateUnknown},
		dispatching: true,
	}
	e.orders[req.ClientOrderID] = record
	e.mu.Unlock()

	response, err := e.venue.Place(ctx, req)
	next := Result{ClientOrderID: req.ClientOrderID, State: StateUnknown}
	if err == nil {
		switch response.Status {
		case "REJECTED":
			next.State = StateRejected
			next.VenueOrderID = response.VenueOrderID
		case "ACCEPTED", "FILLED":
			// 거래소 주문 ID가 없으면 확인한 것으로 보지 않고 UNKNOWN에 남긴다.
			if response.VenueOrderID != "" {
				next.State = StateConfirmed
				next.VenueOrderID = response.VenueOrderID
			}
		}
	}
	// err != nil(응답 유실·전송 오류)이거나 해석할 수 없는 응답이면 UNKNOWN을 유지한다.
	// 여기서 재전송하지 않고 Resolve의 같은 식별자 조회로만 확인한다.

	e.mu.Lock()
	record.result = next
	record.dispatching = false
	e.mu.Unlock()
	return next, nil
}

// Resolve는 결과가 UNKNOWN인 주문을 같은 client order ID로 조회해 확인한다.
//
// 조회 결과가 없거나 조회 자체가 실패하면 재전송하지 않고 UNKNOWN을 유지한다.
// 이미 확인되었거나 거절된 주문에는 추가 조회를 하지 않는다.
func (e *Executor) Resolve(ctx context.Context, clientOrderID string) (Result, error) {
	e.mu.Lock()
	record, ok := e.orders[clientOrderID]
	if !ok {
		e.mu.Unlock()
		return Result{}, fmt.Errorf("%w: %s", ErrOrderNotFound, clientOrderID)
	}
	if record.dispatching || record.result.State != StateUnknown {
		result := record.result
		e.mu.Unlock()
		return result, nil
	}
	e.mu.Unlock()

	found, err := e.venue.Lookup(ctx, clientOrderID)
	if err != nil {
		e.mu.Lock()
		result := record.result
		e.mu.Unlock()
		return result, err
	}
	if !found.Found {
		e.mu.Lock()
		result := record.result
		e.mu.Unlock()
		return result, nil
	}

	next := Result{ClientOrderID: clientOrderID, State: StateUnknown}
	switch found.Status {
	case "REJECTED":
		next.State = StateRejected
		next.VenueOrderID = found.VenueOrderID
	case "ACCEPTED", "FILLED":
		if found.VenueOrderID != "" {
			next.State = StateConfirmed
			next.VenueOrderID = found.VenueOrderID
		}
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if record.result.State != StateUnknown {
		// 먼저 끝난 조회 결과를 뒤늦게 온 조회로 되돌리지 않는다.
		return record.result, nil
	}
	if next.State != StateUnknown {
		record.result = next
	}
	return record.result, nil
}

// Snapshot은 client order ID의 현재 결과를 읽는다.
func (e *Executor) Snapshot(clientOrderID string) (Result, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	record, ok := e.orders[clientOrderID]
	if !ok {
		return Result{}, false
	}
	return record.result, true
}
