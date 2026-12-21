package execution

import (
	"context"
	"errors"
	"sync"
	"testing"
)

type fakeVenue struct {
	mu          sync.Mutex
	placeCalls  int
	lookupCalls int
	place       func(context.Context, Request) (PlaceResponse, error)
	lookup      func(context.Context, string) (LookupResult, error)
}

func (f *fakeVenue) Place(ctx context.Context, req Request) (PlaceResponse, error) {
	f.mu.Lock()
	f.placeCalls++
	place := f.place
	f.mu.Unlock()
	if place == nil {
		return PlaceResponse{}, errors.New("테스트 거래소 전송 함수가 없습니다")
	}
	return place(ctx, req)
}

func (f *fakeVenue) Lookup(ctx context.Context, clientOrderID string) (LookupResult, error) {
	f.mu.Lock()
	f.lookupCalls++
	lookup := f.lookup
	f.mu.Unlock()
	if lookup == nil {
		return LookupResult{}, errors.New("테스트 거래소 조회 함수가 없습니다")
	}
	return lookup(ctx, clientOrderID)
}

func (f *fakeVenue) counts() (place, lookup int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.placeCalls, f.lookupCalls
}

func TestDuplicateRequestSendsOnce(t *testing.T) {
	venue := &fakeVenue{
		place: func(context.Context, Request) (PlaceResponse, error) {
			return PlaceResponse{Status: "ACCEPTED", VenueOrderID: "venue-1"}, nil
		},
	}
	executor := NewExecutor(venue)
	req := Request{
		ClientOrderID: "client-1",
		Symbol:        "BTC",
		Side:          SideBuy,
		Price:         100,
		Qty:           2,
	}

	first, err := executor.Submit(context.Background(), req)
	if err != nil {
		t.Fatalf("첫 주문 전송 오류: %v", err)
	}
	if first.State != StateConfirmed || first.VenueOrderID != "venue-1" {
		t.Fatalf("첫 주문 결과=%+v", first)
	}

	second, err := executor.Submit(context.Background(), req)
	if err != nil {
		t.Fatalf("동일 요청 재전송 오류: %v", err)
	}
	if second != first {
		t.Fatalf("동일 요청 결과=(%+v), want %+v", second, first)
	}
	if place, lookup := venue.counts(); place != 1 || lookup != 0 {
		t.Fatalf("동일 요청이 거래소를 다시 호출했습니다: place=%d lookup=%d", place, lookup)
	}

	changed := req
	changed.Qty = 3
	if _, err := executor.Submit(context.Background(), changed); !errors.Is(err, ErrRequestConflict) {
		t.Fatalf("모순 요청 오류=(%v), want ErrRequestConflict", err)
	}
	if place, _ := venue.counts(); place != 1 {
		t.Fatalf("모순 요청이 거래소를 호출했습니다: place=%d", place)
	}

	other := req
	other.ClientOrderID = "client-2"
	if _, err := executor.Submit(context.Background(), other); err != nil {
		t.Fatalf("다른 주문 전송 오류: %v", err)
	}
	if place, _ := venue.counts(); place != 2 {
		t.Fatalf("다른 주문 전송 횟수=%d, want 2", place)
	}
}

func TestConcurrentDuplicateRequestSendsOnce(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	venue := &fakeVenue{
		place: func(context.Context, Request) (PlaceResponse, error) {
			close(entered)
			<-release
			return PlaceResponse{Status: "ACCEPTED", VenueOrderID: "venue-1"}, nil
		},
	}
	executor := NewExecutor(venue)
	req := Request{
		ClientOrderID: "client-concurrent",
		Symbol:        "BTC",
		Side:          SideSell,
		Price:         100,
		Qty:           1,
	}

	type submission struct {
		result Result
		err    error
	}
	done := make(chan submission, 1)
	go func() {
		result, err := executor.Submit(context.Background(), req)
		done <- submission{result: result, err: err}
	}()

	<-entered
	duplicate, duplicateErr := executor.Submit(context.Background(), req)
	close(release)
	first := <-done

	if duplicateErr != nil {
		t.Fatalf("동시 중복 요청 오류: %v", duplicateErr)
	}
	if duplicate.State != StateUnknown {
		t.Fatalf("전송 중 동시 중복 요청 상태=%q, want %q", duplicate.State, StateUnknown)
	}
	if first.err != nil {
		t.Fatalf("첫 주문 오류: %v", first.err)
	}
	if first.result.State != StateConfirmed || first.result.VenueOrderID != "venue-1" {
		t.Fatalf("첫 주문 결과=%+v", first.result)
	}
	if place, lookup := venue.counts(); place != 1 || lookup != 0 {
		t.Fatalf("동시 중복 요청이 거래소를 다시 호출했습니다: place=%d lookup=%d", place, lookup)
	}
}

func TestLostResponseResolvesByLookup(t *testing.T) {
	lookupResult := LookupResult{}
	venue := &fakeVenue{
		place: func(context.Context, Request) (PlaceResponse, error) {
			return PlaceResponse{}, errors.New("응답 유실")
		},
		lookup: func(context.Context, string) (LookupResult, error) {
			return lookupResult, nil
		},
	}
	executor := NewExecutor(venue)
	req := Request{
		ClientOrderID: "client-lost",
		Symbol:        "BTC",
		Side:          SideBuy,
		Price:         100,
		Qty:           2,
	}

	result, err := executor.Submit(context.Background(), req)
	if err != nil {
		t.Fatalf("응답 유실 주문 오류: %v", err)
	}
	if result.State != StateUnknown || result.VenueOrderID != "" {
		t.Fatalf("응답 유실 결과=%+v, want UNKNOWN", result)
	}

	// 같은 요청을 다시 보내도 거래소 전송을 반복하지 않고 UNKNOWN을 유지한다.
	result, err = executor.Submit(context.Background(), req)
	if err != nil {
		t.Fatalf("응답 유실 뒤 중복 요청 오류: %v", err)
	}
	if result.State != StateUnknown {
		t.Fatalf("중복 요청 뒤 상태=%q, want %q", result.State, StateUnknown)
	}
	if place, lookup := venue.counts(); place != 1 || lookup != 0 {
		t.Fatalf("응답 유실 뒤 재전송했습니다: place=%d lookup=%d", place, lookup)
	}

	// 첫 조회에서 아직 주문이 보이지 않으면 재전송하지 않고 UNKNOWN에 남는다.
	result, err = executor.Resolve(context.Background(), req.ClientOrderID)
	if err != nil {
		t.Fatalf("미발견 조회 오류: %v", err)
	}
	if result.State != StateUnknown {
		t.Fatalf("미발견 조회 뒤 상태=%q, want %q", result.State, StateUnknown)
	}

	lookupResult = LookupResult{Found: true, Status: "ACCEPTED", VenueOrderID: "venue-9"}
	result, err = executor.Resolve(context.Background(), req.ClientOrderID)
	if err != nil {
		t.Fatalf("식별자 조회 오류: %v", err)
	}
	if result.State != StateConfirmed || result.VenueOrderID != "venue-9" {
		t.Fatalf("식별자 조회 결과=%+v, want CONFIRMED venue-9", result)
	}
	if place, lookup := venue.counts(); place != 1 || lookup != 2 {
		t.Fatalf("조회 뒤 호출 횟수: place=%d lookup=%d", place, lookup)
	}

	// 이미 확인한 주문은 다시 조회하지 않는다.
	result, err = executor.Resolve(context.Background(), req.ClientOrderID)
	if err != nil {
		t.Fatalf("확인 주문 재조회 오류: %v", err)
	}
	if result.State != StateConfirmed {
		t.Fatalf("확인 주문 상태=%q", result.State)
	}
	if _, lookup := venue.counts(); lookup != 2 {
		t.Fatalf("확인 주문을 다시 조회했습니다: lookup=%d", lookup)
	}
}

func TestResolveLookupErrorKeepsUnknown(t *testing.T) {
	venue := &fakeVenue{
		place: func(context.Context, Request) (PlaceResponse, error) {
			return PlaceResponse{}, errors.New("응답 유실")
		},
		lookup: func(context.Context, string) (LookupResult, error) {
			return LookupResult{}, errors.New("조회 시간 초과")
		},
	}
	executor := NewExecutor(venue)
	req := Request{
		ClientOrderID: "client-lookup-error",
		Symbol:        "BTC",
		Side:          SideBuy,
		Price:         100,
		Qty:           1,
	}
	if _, err := executor.Submit(context.Background(), req); err != nil {
		t.Fatalf("주문 오류: %v", err)
	}
	result, err := executor.Resolve(context.Background(), req.ClientOrderID)
	if err == nil {
		t.Fatal("조회 오류가 전달되지 않았습니다")
	}
	if result.State != StateUnknown {
		t.Fatalf("조회 오류 뒤 상태=%q, want %q", result.State, StateUnknown)
	}
	if place, lookup := venue.counts(); place != 1 || lookup != 1 {
		t.Fatalf("조회 오류 뒤 호출 횟수: place=%d lookup=%d", place, lookup)
	}
}

func TestExplicitRejectionIsTerminal(t *testing.T) {
	venue := &fakeVenue{
		place: func(context.Context, Request) (PlaceResponse, error) {
			return PlaceResponse{Status: "REJECTED", VenueOrderID: "venue-rejected"}, nil
		},
		lookup: func(context.Context, string) (LookupResult, error) {
			t.Fatal("명시적 거절 주문을 조회했습니다")
			return LookupResult{}, nil
		},
	}
	executor := NewExecutor(venue)
	req := Request{
		ClientOrderID: "client-rejected",
		Symbol:        "BTC",
		Side:          SideBuy,
		Price:         100,
		Qty:           1,
	}
	result, err := executor.Submit(context.Background(), req)
	if err != nil {
		t.Fatalf("거절 주문 오류: %v", err)
	}
	if result.State != StateRejected || result.VenueOrderID != "venue-rejected" {
		t.Fatalf("거절 결과=%+v", result)
	}
	result, err = executor.Resolve(context.Background(), req.ClientOrderID)
	if err != nil || result.State != StateRejected {
		t.Fatalf("거절 주문 Resolve=(%+v, %v)", result, err)
	}
}
