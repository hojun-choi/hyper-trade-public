// Package scheduler는 제품 Hyperliquid REST admission gate의 전역 한도, 일반 레인 한도,
// 전송 전 예약·정산, 429 cooldown·Retry-After 제약을 표준 라이브러리만으로 보여 주는
// 교육용 축소 모델이다. 실제 HTTP 전송, 인증, 전략, 운영 설정은 들어 있지 않다.
package scheduler

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	restGlobalBudgetWeight  = 1200
	restGeneralBudgetWeight = 960
	restWindowMs            = 60000
	restDefaultCooldownMs   = 60000
	restMaxTimerDelayMs     = math.MaxInt32
)

var (
	errAborted       = errors.New("request aborted")
	errInvalidWeight = errors.New("weight must be positive")
	errCommitDenied  = errors.New("rest admission commit denied")
)

type gateLane int

const (
	gateLanePriority gateLane = iota
	gateLaneGeneral
)

func (l gateLane) String() string {
	if l == gateLanePriority {
		return "priority"
	}
	return "general"
}

type gateTimer interface {
	Stop()
}

type stdGateTimer struct {
	timer *time.Timer
}

func (t stdGateTimer) Stop() {
	if t.timer != nil {
		t.timer.Stop()
	}
}

var monotonicBase = time.Now()

// monoNowMs는 제품과 같이 프로세스 단조 기준 경과 밀리초다.
func monoNowMs() int64 {
	return time.Since(monotonicBase).Milliseconds()
}

func defaultGateSetTimer(delayMs int64, fn func()) gateTimer {
	if delayMs < 0 {
		delayMs = 0
	}
	if delayMs > restMaxTimerDelayMs {
		delayMs = restMaxTimerDelayMs
	}
	return stdGateTimer{timer: time.AfterFunc(time.Duration(delayMs)*time.Millisecond, fn)}
}

type gateOptions struct {
	nowMs             func() int64
	setTimer          func(int64, func()) gateTimer
	globalBudget      int
	generalBudget     int
	windowMs          int64
	defaultCooldownMs int64
}

type usedWeightEntry struct {
	atMs       int64
	weight     int
	lane       gateLane
	definitive bool
}

type gateReservation struct {
	id          uint64
	lane        gateLane
	weight      int
	grantedAtMs int64
	started     bool
}

type gatePermit struct {
	id     uint64
	lane   gateLane
	weight int
}

type gateWaitResult struct {
	permit       *gatePermit
	waitedMs     int64
	waitedReason string
}

type gateWaiter struct {
	lane       gateLane
	weight     int
	queuedAtMs int64
	reason     string
	result     chan gateWaitResult
}

type gateBlock struct {
	reason              string
	blockedBy           string
	cooldownRemainingMs int64
}

type gateCommitResult struct {
	ok                  bool
	reason              string
	blockedBy           string
	cooldownRemainingMs int64
}

type gateRateLimitApply struct {
	durationMs  int64
	remainingMs int64
	extended    bool
}

type restGateSnapshot struct {
	globalBudgetWeight    int
	generalBudgetWeight   int
	usedGlobalWeight      int
	usedGeneralWeight     int
	reservedGlobalWeight  int
	reservedGeneralWeight int
	unknownSettledCount   int
	unknownSettledWeight  int
	cooldownRemainingMs   int64
	lastWaitReason        string
	waitingPriority       int
	waitingGeneral        int
	oldestWaitMs          int64
	reservations          int
}

// 축소 모델: 제품 restAdmissionGate의 핵심 구조와 규칙만 남겼다.
// 최근 60초 사용 가중치와 전송 전 예약 가중치 합이 전역 1,200을 넘지 않고,
// 일반 레인은 추가로 960을 넘지 않는다. 우선 레인은 전역과 cooldown만 본다.
// 같은 레인은 FIFO이고, 우선 대기가 있으면 일반 레인은 eligible이 되지 않는다.
// 429 cooldown은 모든 레인을 막고 겹치는 429는 종료 시각을 연장만 한다.
type restAdmissionGate struct {
	mu sync.Mutex

	nowMs    func() int64
	setTimer func(int64, func()) gateTimer

	globalBudget      int
	generalBudget     int
	windowMs          int64
	defaultCooldownMs int64

	used         []usedWeightEntry
	reservations map[uint64]*gateReservation
	waiters      []*gateWaiter
	seq          uint64

	cooldownDeadlineMs int64
	wakeTimer          gateTimer
	wakeSeq            uint64
	lastWaitReason     string
}

func newRestAdmissionGate(options gateOptions) *restAdmissionGate {
	nowFn := options.nowMs
	if nowFn == nil {
		nowFn = monoNowMs
	}
	timerFn := options.setTimer
	if timerFn == nil {
		timerFn = defaultGateSetTimer
	}
	globalBudget := options.globalBudget
	if globalBudget <= 0 {
		globalBudget = restGlobalBudgetWeight
	}
	generalBudget := options.generalBudget
	if generalBudget <= 0 {
		generalBudget = restGeneralBudgetWeight
	}
	windowMs := options.windowMs
	if windowMs <= 0 {
		windowMs = restWindowMs
	}
	defaultCooldownMs := options.defaultCooldownMs
	if defaultCooldownMs <= 0 {
		defaultCooldownMs = restDefaultCooldownMs
	}
	return &restAdmissionGate{
		nowMs:             nowFn,
		setTimer:          timerFn,
		globalBudget:      globalBudget,
		generalBudget:     generalBudget,
		windowMs:          windowMs,
		defaultCooldownMs: defaultCooldownMs,
		reservations:      make(map[uint64]*gateReservation),
	}
}

func (g *restAdmissionGate) acquire(ctx context.Context, lane gateLane, weight int) (*gatePermit, int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil, 0, errAborted
	}
	if weight <= 0 {
		return nil, 0, errInvalidWeight
	}

	g.mu.Lock()
	now := g.nowMs()
	g.pruneLocked(now)
	g.expireCooldownLocked(now)
	blocked := g.blockReasonLocked(lane, weight, now)
	if blocked == nil && g.hasSameLaneWaiterLocked(lane) {
		blocked = &gateBlock{
			reason:    g.headWaitReasonLocked(lane),
			blockedBy: "SAME_LANE_WAITER",
		}
	}
	if blocked == nil {
		permit := g.grantLocked(lane, weight, now)
		g.mu.Unlock()
		return permit, 0, nil
	}

	waiter := &gateWaiter{
		lane:       lane,
		weight:     weight,
		queuedAtMs: now,
		reason:     blocked.reason,
		result:     make(chan gateWaitResult, 1),
	}
	g.waiters = append(g.waiters, waiter)
	if blocked.reason == "GLOBAL_BUDGET" || blocked.reason == "GENERAL_BUDGET" || blocked.reason == "RATE_LIMIT" {
		g.lastWaitReason = blocked.reason
	}
	g.pumpLocked(now)
	g.mu.Unlock()

	select {
	case res := <-waiter.result:
		return res.permit, res.waitedMs, nil
	case <-ctx.Done():
		g.mu.Lock()
		removed := g.removeWaiterLocked(waiter)
		if removed {
			g.pumpLocked(g.nowMs())
			g.mu.Unlock()
			return nil, 0, errAborted
		}
		g.mu.Unlock()
		// pump가 같은 잠금 구간에서 이미 permit을 보냈으면 미전송 예약을 회수한다.
		res := <-waiter.result
		if res.permit != nil {
			g.release(res.permit)
		}
		return nil, 0, errAborted
	}
}

func (g *restAdmissionGate) commit(permit *gatePermit) gateCommitResult {
	if permit == nil {
		return gateCommitResult{ok: false, reason: "CANCELED", blockedBy: "RELEASED"}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	held := g.heldReservationLocked(permit)
	if held == nil {
		return gateCommitResult{ok: false, reason: "CANCELED", blockedBy: "RELEASED"}
	}
	if held.started {
		return gateCommitResult{ok: false, reason: "CANCELED", blockedBy: "ALREADY_STARTED"}
	}
	now := g.nowMs()
	g.expireCooldownLocked(now)
	if remaining := g.cooldownRemainingLocked(now); remaining > 0 {
		return gateCommitResult{
			ok:                  false,
			reason:              "RATE_LIMIT",
			blockedBy:           "COOLDOWN",
			cooldownRemainingMs: remaining,
		}
	}
	held.started = true
	return gateCommitResult{ok: true}
}

func (g *restAdmissionGate) settle(permit *gatePermit, actualWeight int, definitive bool) bool {
	if permit == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	held := g.heldReservationLocked(permit)
	if held == nil || !held.started {
		return false
	}
	delete(g.reservations, held.id)
	if actualWeight < 0 {
		actualWeight = 0
	}
	now := g.nowMs()
	g.pruneLocked(now)
	g.used = append(g.used, usedWeightEntry{
		atMs:       now,
		weight:     actualWeight,
		lane:       held.lane,
		definitive: definitive,
	})
	g.pumpLocked(now)
	return true
}

func (g *restAdmissionGate) release(permit *gatePermit) bool {
	if permit == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	held := g.heldReservationLocked(permit)
	if held == nil || held.started {
		return false
	}
	delete(g.reservations, held.id)
	g.pumpLocked(g.nowMs())
	return true
}

func (g *restAdmissionGate) noteRateLimit(durationMs int64) gateRateLimitApply {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.nowMs()
	if durationMs <= 0 {
		durationMs = g.defaultCooldownMs
	}
	proposed := now + durationMs
	if durationMs > math.MaxInt64-now {
		proposed = math.MaxInt64
	}
	extended := proposed > g.cooldownDeadlineMs
	if extended {
		g.cooldownDeadlineMs = proposed
	}
	g.pumpLocked(now)
	remaining := g.cooldownRemainingLocked(now)
	return gateRateLimitApply{
		durationMs:  durationMs,
		remainingMs: remaining,
		extended:    extended,
	}
}

func (g *restAdmissionGate) snapshot() restGateSnapshot {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.nowMs()
	g.pruneLocked(now)
	g.expireCooldownLocked(now)

	snap := restGateSnapshot{
		globalBudgetWeight:  g.globalBudget,
		generalBudgetWeight: g.generalBudget,
		cooldownRemainingMs: g.cooldownRemainingLocked(now),
		lastWaitReason:      g.lastWaitReason,
		reservations:        len(g.reservations),
	}
	for _, entry := range g.used {
		snap.usedGlobalWeight += entry.weight
		if entry.lane == gateLaneGeneral {
			snap.usedGeneralWeight += entry.weight
		}
		if !entry.definitive {
			snap.unknownSettledCount++
			snap.unknownSettledWeight += entry.weight
		}
	}
	for _, held := range g.reservations {
		snap.reservedGlobalWeight += held.weight
		if held.lane == gateLaneGeneral {
			snap.reservedGeneralWeight += held.weight
		}
	}
	for _, waiter := range g.waiters {
		if waiter.lane == gateLanePriority {
			snap.waitingPriority++
		} else {
			snap.waitingGeneral++
		}
		age := now - waiter.queuedAtMs
		if age > snap.oldestWaitMs {
			snap.oldestWaitMs = age
		}
	}
	return snap
}

// 축소 모델: 제품 Info의 허가→commit→정산 흐름 중 재시도 제약만 남겼다.
// commit이 cooldown으로 거절되면 미전송 예약을 회수하고 다시 허가를 기다린다.
func (g *restAdmissionGate) acquireCommitted(ctx context.Context, lane gateLane, weight int) (*gatePermit, error) {
	for {
		permit, _, err := g.acquire(ctx, lane, weight)
		if err != nil {
			return nil, err
		}
		if ctx.Err() != nil {
			g.release(permit)
			return nil, errAborted
		}
		committed := g.commit(permit)
		if committed.ok {
			return permit, nil
		}
		g.release(permit)
		if committed.reason == "RATE_LIMIT" && committed.blockedBy == "COOLDOWN" {
			continue
		}
		if committed.reason == "CANCELED" {
			return nil, errAborted
		}
		return nil, errCommitDenied
	}
}

func (g *restAdmissionGate) heldReservationLocked(permit *gatePermit) *gateReservation {
	if permit == nil {
		return nil
	}
	return g.reservations[permit.id]
}

func (g *restAdmissionGate) grantLocked(lane gateLane, weight int, now int64) *gatePermit {
	g.seq++
	held := &gateReservation{
		id:          g.seq,
		lane:        lane,
		weight:      weight,
		grantedAtMs: now,
	}
	g.reservations[held.id] = held
	return &gatePermit{id: held.id, lane: held.lane, weight: held.weight}
}

func (g *restAdmissionGate) blockReasonLocked(lane gateLane, weight int, now int64) *gateBlock {
	if cooling := g.cooldownRemainingLocked(now); cooling > 0 {
		return &gateBlock{reason: "RATE_LIMIT", blockedBy: "COOLDOWN", cooldownRemainingMs: cooling}
	}
	if lane == gateLaneGeneral && g.hasPriorityWaiterLocked() {
		return &gateBlock{reason: "GLOBAL_BUDGET", blockedBy: "PRIORITY_WAITER"}
	}
	globalUsed := g.usedSumLocked(false) + g.reservedSumLocked(false)
	if globalUsed+weight > g.globalBudget {
		return &gateBlock{reason: "GLOBAL_BUDGET", blockedBy: "GLOBAL_BUDGET"}
	}
	if lane == gateLaneGeneral {
		generalUsed := g.usedSumLocked(true) + g.reservedSumLocked(true)
		if generalUsed+weight > g.generalBudget {
			return &gateBlock{reason: "GENERAL_BUDGET", blockedBy: "GENERAL_BUDGET"}
		}
	}
	return nil
}

func (g *restAdmissionGate) pumpLocked(now int64) {
	g.pruneLocked(now)
	g.expireCooldownLocked(now)
	for _, lane := range [2]gateLane{gateLanePriority, gateLaneGeneral} {
		for {
			index := g.findWaiterIndexLocked(lane)
			if index < 0 {
				break
			}
			if lane == gateLaneGeneral && g.hasPriorityWaiterLocked() {
				break
			}
			waiter := g.waiters[index]
			blocked := g.blockReasonLocked(lane, waiter.weight, now)
			if blocked != nil {
				break
			}
			copy(g.waiters[index:], g.waiters[index+1:])
			g.waiters = g.waiters[:len(g.waiters)-1]
			permit := g.grantLocked(lane, waiter.weight, now)
			waitedMs := now - waiter.queuedAtMs
			if waitedMs < 0 {
				waitedMs = 0
			}
			waiter.result <- gateWaitResult{
				permit:       permit,
				waitedMs:     waitedMs,
				waitedReason: waiter.reason,
			}
		}
	}
	g.scheduleWakeLocked(now)
}

func (g *restAdmissionGate) scheduleWakeLocked(now int64) {
	if g.wakeTimer != nil {
		g.wakeTimer.Stop()
		g.wakeTimer = nil
	}
	g.wakeSeq++
	if len(g.waiters) == 0 {
		return
	}
	var earliest int64 = -1
	if cooling := g.cooldownRemainingLocked(now); cooling > 0 {
		earliest = cooling
	}
	for _, entry := range g.used {
		expiresIn := entry.atMs + g.windowMs - now
		if expiresIn > 0 && (earliest < 0 || expiresIn < earliest) {
			earliest = expiresIn
		}
	}
	if earliest < 0 {
		return
	}
	delay := earliest
	if delay > restMaxTimerDelayMs {
		delay = restMaxTimerDelayMs
	}
	seq := g.wakeSeq
	g.wakeTimer = g.setTimer(delay, func() {
		g.mu.Lock()
		if seq == g.wakeSeq {
			g.wakeTimer = nil
			g.pumpLocked(g.nowMs())
		}
		g.mu.Unlock()
	})
}

func (g *restAdmissionGate) removeWaiterLocked(target *gateWaiter) bool {
	for index, waiter := range g.waiters {
		if waiter != target {
			continue
		}
		copy(g.waiters[index:], g.waiters[index+1:])
		g.waiters = g.waiters[:len(g.waiters)-1]
		return true
	}
	return false
}

func (g *restAdmissionGate) findWaiterIndexLocked(lane gateLane) int {
	for index, waiter := range g.waiters {
		if waiter.lane == lane {
			return index
		}
	}
	return -1
}

func (g *restAdmissionGate) hasPriorityWaiterLocked() bool {
	for _, waiter := range g.waiters {
		if waiter.lane == gateLanePriority {
			return true
		}
	}
	return false
}

func (g *restAdmissionGate) hasSameLaneWaiterLocked(lane gateLane) bool {
	return g.findWaiterIndexLocked(lane) >= 0
}

func (g *restAdmissionGate) headWaitReasonLocked(lane gateLane) string {
	for _, waiter := range g.waiters {
		if waiter.lane == lane {
			if waiter.reason != "" {
				return waiter.reason
			}
			return "GLOBAL_BUDGET"
		}
	}
	return "GLOBAL_BUDGET"
}

func (g *restAdmissionGate) usedSumLocked(onlyGeneral bool) int {
	total := 0
	for _, entry := range g.used {
		if onlyGeneral && entry.lane != gateLaneGeneral {
			continue
		}
		total += entry.weight
	}
	return total
}

func (g *restAdmissionGate) reservedSumLocked(onlyGeneral bool) int {
	total := 0
	for _, held := range g.reservations {
		if onlyGeneral && held.lane != gateLaneGeneral {
			continue
		}
		total += held.weight
	}
	return total
}

func (g *restAdmissionGate) pruneLocked(now int64) {
	cutoff := now - g.windowMs
	index := 0
	for index < len(g.used) && g.used[index].atMs <= cutoff {
		index++
	}
	if index == 0 {
		return
	}
	if index >= len(g.used) {
		g.used = nil
		return
	}
	copy(g.used, g.used[index:])
	g.used = g.used[:len(g.used)-index]
}

func (g *restAdmissionGate) cooldownRemainingLocked(now int64) int64 {
	if g.cooldownDeadlineMs <= now {
		return 0
	}
	return g.cooldownDeadlineMs - now
}

func (g *restAdmissionGate) expireCooldownLocked(now int64) {
	if g.cooldownDeadlineMs > 0 && now >= g.cooldownDeadlineMs {
		g.cooldownDeadlineMs = 0
	}
}

type retryAfterResult struct {
	retryAfterMs int64
	hasValue     bool
	source       string
}

// 축소 모델: 제품은 RFC 9110의 세 HTTP-date 형식과 unsigned 초를 자체 파서로 엄격히
// 검증하고 0·음수·과거 시각·형식 오류를 60초 cooldown fallback으로 보낸다.
// 여기서는 같은 경계를 표준 net/http 파서로 축약해 보존한다.
func parseRetryAfterMs(header string, receivedAt time.Time) retryAfterResult {
	fallback := retryAfterResult{source: "FALLBACK"}
	text := strings.TrimSpace(header)
	if text == "" {
		return fallback
	}
	if isUnsignedDecimal(text) {
		seconds, err := strconv.ParseInt(text, 10, 64)
		if err != nil || seconds <= 0 {
			return fallback
		}
		if seconds > math.MaxInt64/1000 {
			return fallback
		}
		return retryAfterResult{retryAfterMs: seconds * 1000, hasValue: true, source: "SECONDS"}
	}
	parsed, err := http.ParseTime(text)
	if err != nil {
		return fallback
	}
	delta := parsed.UnixMilli() - receivedAt.UnixMilli()
	if delta <= 0 {
		return fallback
	}
	return retryAfterResult{retryAfterMs: delta, hasValue: true, source: "HTTP_DATE"}
}

func isUnsignedDecimal(text string) bool {
	if text == "" {
		return false
	}
	for index := 0; index < len(text); index++ {
		if text[index] < '0' || text[index] > '9' {
			return false
		}
	}
	return true
}
