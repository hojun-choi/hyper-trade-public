// Hyperliquid info REST 전송 전 공유 admission 게이트.
//
// - 어댑터 인스턴스 하나가 현재 포지션·이력 페이지·orderStatus의 모든 전송을 이 게이트로
//   통과시킨다. 업무 큐·재시도·coverage 소유권은 호출자에 그대로 둔다.
// - 최근 60초 창의 사용 가중치 + 예약 가중치가 전역 1,200을 넘지 않는다.
// - 일반 레인은 추가로 960을 넘지 않는다. 우선 레인은 전역/cooldown만 본다.
// - 같은 레인은 FIFO이고, 우선 대기가 있으면 일반 레인은 eligible이 되지 않는다(우선 요청 보호).
// - 새로 도착한 작업도 같은 레인 head 뒤에 선다(즉시 admission 우회 금지).
// - 429 cooldown은 모든 레인을 막고, 겹치는 429는 기존 종료 시각을 연장만 한다.
// - 예약은 전송 전 permit으로 잡는다. 결과를 알면 settle로 실제 가중치를 청구하고,
//   알 수 없으면 예약 가중치를 그대로 청구한다(보수). 미전송 permit은 release한다.
// - permit은 단일 사용이다. commit이 전송 시작을 표시하고, 이미 시작한 permit만 정산한다.
// - 대기·원장 시간은 단조 시계(performance.now)다. 외부에 내보내는 벽시계는 Date.now에서
//   같은 시점의 값을 따로 읽어 표시한다. 격리 시험은 두 시계를 모두 주입할 수 있다.

export const REST_GATE_GLOBAL_BUDGET = 1_200;
export const REST_GATE_GENERAL_BUDGET = 960;
export const REST_GATE_WINDOW_MS = 60_000;
export const REST_GATE_DEFAULT_COOLDOWN_MS = 60_000;

export const REST_GATE_LANE = Object.freeze({
  PRIORITY: 'priority',
  GENERAL: 'general',
});

const MAX_TIMER_DELAY_MS = 2_147_483_647;

function defaultMonoNow() {
  const perf = globalThis.performance;
  if (perf && typeof perf.now === 'function') return () => perf.now();
  return () => Date.now();
}

function defaultTimers() {
  return {
    set: (fn, ms) => {
      // Node 타이머는 2^31-1을 넘는 지연을 1 ms로 절삭한다. 먼 cooldown이 순간 재시도를
      // 만들지 않도록 상한으로 자르고, 그때 다시 예약한다.
      const timer = setTimeout(fn, Math.min(Math.max(0, ms), MAX_TIMER_DELAY_MS));
      timer.unref?.();
      return timer;
    },
    clear: (timer) => clearTimeout(timer),
  };
}

export class RestAdmissionGate {
  #monoNow;
  #wallNow;
  #setTimer;
  #clearTimer;
  #globalBudget;
  #generalBudget;
  #windowMs;
  #defaultCooldownMs;

  #closed = false;
  #used = [];
  #reservations = new Map();
  #waiters = [];
  #reservationSequence = 0;
  #cooldownDeadlineMs = null;
  #wakeTimer = null;
  // 가장 최근에 실제로 대기를 시작한 사유(계약 허용 값만).
  #lastWaitReason = null;

  constructor({
    monoNow = null,
    wallNow = () => Date.now(),
    now = null,
    setTimer = null,
    clearTimer = null,
    globalBudget = REST_GATE_GLOBAL_BUDGET,
    generalBudget = REST_GATE_GENERAL_BUDGET,
    windowMs = REST_GATE_WINDOW_MS,
    defaultCooldownMs = REST_GATE_DEFAULT_COOLDOWN_MS,
  } = {}) {
    const timers = defaultTimers();
    // now는 과거 시험용 별칭이다. 단조 기준으로만 쓰고 벽시계는 wallNow에서 읽는다.
    const mono = monoNow ?? now ?? defaultMonoNow();
    this.#monoNow = typeof mono === 'function' ? mono : defaultMonoNow();
    this.#wallNow = typeof wallNow === 'function' ? wallNow : () => Date.now();
    this.#setTimer = typeof setTimer === 'function' ? setTimer : timers.set;
    this.#clearTimer = typeof clearTimer === 'function' ? clearTimer : timers.clear;
    this.#globalBudget = positiveInteger(globalBudget, REST_GATE_GLOBAL_BUDGET);
    this.#generalBudget = positiveInteger(generalBudget, REST_GATE_GENERAL_BUDGET);
    this.#windowMs = positiveInteger(windowMs, REST_GATE_WINDOW_MS);
    this.#defaultCooldownMs = positiveInteger(defaultCooldownMs, REST_GATE_DEFAULT_COOLDOWN_MS);
  }

  get closed() {
    return this.#closed;
  }

  get defaultCooldownMs() {
    return this.#defaultCooldownMs;
  }

  // 이미 전송한 요청의 정산은 계속 받는다. 대기자와 미전송 permit만 취소한다.
  // 창 사용량·cooldown 원장은 보존하므로 같은 인스턴스를 다시 열어도 예산이 되살아나지 않는다.
  close() {
    if (this.#closed) return { closed: true, canceled: 0, revoked: 0 };
    this.#closed = true;
    this.#clearWakeTimer();
    const canceled = this.#waiters.length;
    for (const waiter of this.#waiters.splice(0)) {
      this.#detachWaiter(waiter);
      waiter.resolve({ ok: false, reason: 'CANCELED', waitedReason: waiter.reason, waitedMs: this.#elapsed(waiter) });
    }
    let revoked = 0;
    for (const [id, held] of [...this.#reservations.entries()]) {
      if (held.started) continue;
      this.#reservations.delete(id);
      revoked += 1;
    }
    return { closed: true, canceled, revoked };
  }

  // 같은 인스턴스를 다시 start할 때 쓴다. 창 사용량·cooldown은 보존한다.
  // close에서 회수한 미전송 permit은 되살리지 않는다.
  reopen() {
    this.#closed = false;
  }

  // 즉시 eligible이면 동기적으로 permit을 발급하고, 아니면 대기한다.
  // 반환: {ok:true, permit, waitedMs, immediate} | {ok:false, reason, waitedMs}
  async acquire({ lane = REST_GATE_LANE.GENERAL, weight = 2, signal = null, onQueued = null } = {}) {
    const normalizedLane = normalizeLane(lane);
    const normalizedWeight = requireWeight(weight);
    if (this.#closed) return { ok: false, reason: 'CANCELED', waitedMs: 0 };
    if (signal?.aborted === true) return { ok: false, reason: 'CANCELED', waitedMs: 0 };

    const now = this.#monoNow();
    this.#prune(now);
    this.#expireCooldown(now);
    // 같은 레인에 이미 대기자가 있으면 새 작업도 그 뒤에 선다(즉시 admission 우회 금지).
    // 이때 보고하는 사유는 앞선 head를 실제로 막고 있는 예산/cooldown 사유다.
    const blocked = this.#blockReason(normalizedLane, normalizedWeight, now)
      ?? (this.#hasSameLaneWaiter(normalizedLane)
        ? { reason: this.#headWaitReason(normalizedLane), blocked_by: 'SAME_LANE_WAITER' }
        : null);
    if (blocked === null) {
      const permit = this.#grant(normalizedLane, normalizedWeight, now);
      return { ok: true, permit, waitedMs: 0, immediate: true };
    }

    return new Promise((resolve) => {
      const waiter = {
        lane: normalizedLane,
        weight: normalizedWeight,
        resolve,
        signal,
        onAbort: null,
        queuedAt: now,
        // 대기가 시작된 실제 사유(로그의 reason과 대기 종료 사유를 맞춘다).
        reason: blocked.reason,
      };
      if (signal) {
        waiter.onAbort = () => {
          const index = this.#waiters.indexOf(waiter);
          if (index < 0) return;
          this.#waiters.splice(index, 1);
          this.#detachWaiter(waiter);
          resolve({ ok: false, reason: 'CANCELED', waitedReason: waiter.reason, waitedMs: this.#elapsed(waiter) });
          this.#pump(this.#monoNow());
        };
        signal.addEventListener('abort', waiter.onAbort, { once: true });
      }
      this.#waiters.push(waiter);
      if (typeof onQueued === 'function') {
        onQueued({
          reason: blocked.reason,
          blocked_by: blocked.blocked_by,
          cooldown_remaining_ms: blocked.cooldown_remaining_ms ?? null,
          queue_depth: this.#waiters.length,
        });
      }
      // 실제 대기 시작 사유만 최근 값으로 남긴다(초기 null, 계약 허용 3종).
      if (blocked.reason === 'GLOBAL_BUDGET' || blocked.reason === 'GENERAL_BUDGET'
        || blocked.reason === 'RATE_LIMIT') {
        this.#lastWaitReason = blocked.reason;
      }
      this.#pump(now);
    });
  }

  // 대기하지 않는 즉시 admission. source의 권위 검증처럼 tick 안에서 기다릴 수 없는 경로가 쓴다.
  // 새 작업도 같은 레인 head 뒤에 선다. 반환: {ok:true, permit} | {ok:false, reason, blocked_by}
  tryAcquire({ lane = REST_GATE_LANE.GENERAL, weight = 2 } = {}) {
    const normalizedLane = normalizeLane(lane);
    const normalizedWeight = requireWeight(weight);
    if (this.#closed) return { ok: false, reason: 'CANCELED', blocked_by: 'CLOSED' };
    const now = this.#monoNow();
    this.#prune(now);
    this.#expireCooldown(now);
    if (this.#hasSameLaneWaiter(normalizedLane)) {
      return { ok: false, reason: this.#headWaitReason(normalizedLane), blocked_by: 'SAME_LANE_WAITER' };
    }
    const blocked = this.#blockReason(normalizedLane, normalizedWeight, now);
    if (blocked !== null) return { ok: false, reason: blocked.reason, blocked_by: blocked.blocked_by };
    return { ok: true, permit: this.#grant(normalizedLane, normalizedWeight, now) };
  }

  // grant 뒤 fetch 직전 재확인. 성공 시 permit에 전송 시작을 표시한다(단일 사용).
  // 마이크로태스크 사이에 새 cooldown/종료가 활성화됐으면 전송하지 않도록 호출자가
  // 결과를 보고 release한다. 반환: {ok:true} | {ok:false, reason, blocked_by, ...}
  commit(permit) {
    const held = this.#heldReservation(permit);
    if (held === null) return { ok: false, reason: 'CANCELED', blocked_by: 'RELEASED' };
    if (held.started) return { ok: false, reason: 'CANCELED', blocked_by: 'ALREADY_STARTED' };
    if (this.#closed) return { ok: false, reason: 'CANCELED', blocked_by: 'CLOSED' };
    const now = this.#monoNow();
    this.#expireCooldown(now);
    const remaining = this.#cooldownRemaining(now);
    if (remaining > 0) {
      return {
        ok: false,
        reason: 'RATE_LIMIT',
        blocked_by: 'COOLDOWN',
        cooldown_remaining_ms: remaining,
        cooldown_until_at: this.#cooldownWallIso(remaining),
      };
    }
    held.started = true;
    held.startedAtMs = now;
    held.startedAt = this.#wallNow();
    return {
      ok: true,
      started_at: held.startedAt,
      waited_ms: Math.max(0, now - held.grantedAtMs),
    };
  }

  // 실제 가중치 청구. actualWeight가 null/undefined면 예약 가중치를 그대로 청구한다(보수).
  // definitive=false(가중치 불명)도 같은 60초 원장에 남겨 상태의 estimate_confidence LOW 판정에
  // 쓴다. 이미 시작한 permit만 정산한다. 반환: 실제로 청구했는지 여부.
  settle(permit, { actualWeight = null, definitive = null } = {}) {
    const held = this.#heldReservation(permit);
    if (held === null || held.started !== true) return false;
    this.#reservations.delete(permit.id);
    const known = actualWeight !== null && actualWeight !== undefined;
    const charged = known ? nonNegativeWeight(actualWeight) : held.weight;
    const isDefinitive = definitive === null ? known : definitive === true;
    const now = this.#monoNow();
    this.#prune(now);
    this.#used.push({ at: now, weight: charged, lane: held.lane, definitive: isDefinitive });
    this.#pump(now);
    return true;
  }

  // 전송 전 취소·거부. 사용량을 청구하지 않고 예약만 해제한다(이미 시작한 permit은 거절).
  release(permit) {
    const held = this.#heldReservation(permit);
    if (held === null || held.started === true) return false;
    this.#reservations.delete(permit.id);
    this.#pump(this.#monoNow());
    return true;
  }

  // 429 cooldown. 겹치는 429는 종료 시각을 연장만 한다.
  noteRateLimit(retryAfterMs) {
    const now = this.#monoNow();
    const duration = positiveInteger(retryAfterMs, this.#defaultCooldownMs);
    const currentDeadline = this.#cooldownDeadlineMs ?? 0;
    const proposed = now + duration;
    const extended = proposed > currentDeadline;
    if (extended) this.#cooldownDeadlineMs = proposed;
    this.#pump(now);
    const remaining = this.#cooldownRemaining(now);
    return {
      until_at: this.#cooldownWallIso(remaining),
      duration_ms: duration,
      remaining_ms: remaining,
      extended,
    };
  }

  snapshot() {
    const now = this.#monoNow();
    this.#prune(now);
    this.#expireCooldown(now);
    let usedGlobal = 0;
    let usedGeneral = 0;
    let unknownCount = 0;
    let unknownWeight = 0;
    for (const entry of this.#used) {
      usedGlobal += entry.weight;
      if (entry.lane === REST_GATE_LANE.GENERAL) usedGeneral += entry.weight;
      if (entry.definitive !== true) {
        unknownCount += 1;
        unknownWeight += entry.weight;
      }
    }
    let reservedGlobal = 0;
    let reservedGeneral = 0;
    for (const held of this.#reservations.values()) {
      reservedGlobal += held.weight;
      if (held.lane === REST_GATE_LANE.GENERAL) reservedGeneral += held.weight;
    }
    let priorityWaiters = 0;
    let generalWaiters = 0;
    let oldestWaitMs = 0;
    for (const waiter of this.#waiters) {
      if (waiter.lane === REST_GATE_LANE.PRIORITY) priorityWaiters += 1;
      else generalWaiters += 1;
      const age = now - waiter.queuedAt;
      if (age > oldestWaitMs) oldestWaitMs = age;
    }
    const remaining = this.#cooldownRemaining(now);
    return {
      closed: this.#closed,
      window_ms: this.#windowMs,
      global_budget_weight: this.#globalBudget,
      general_budget_weight: this.#generalBudget,
      used_global_weight: usedGlobal,
      used_general_weight: usedGeneral,
      reserved_global_weight: reservedGlobal,
      reserved_general_weight: reservedGeneral,
      cooldown_remaining_ms: remaining,
      cooldown_until_at: remaining > 0 ? this.#cooldownWallIso(remaining) : null,
      // 같은 60초 창에서 미상(보수 예약) 정산이 남아 있으면 상태 신뢰도 LOW의 근거다.
      unknown_settled_count: unknownCount,
      unknown_settled_weight: unknownWeight,
      last_wait_reason: this.#lastWaitReason,
      waiters: {
        priority: priorityWaiters,
        general: generalWaiters,
        oldest_wait_ms: this.#waiters.length > 0 ? oldestWaitMs : null,
      },
      reservations: this.#reservations.size,
    };
  }

  #heldReservation(permit) {
    if (!permit || typeof permit !== 'object') return null;
    return this.#reservations.get(permit.id) ?? null;
  }

  #grant(lane, weight, now) {
    const held = {
      id: ++this.#reservationSequence,
      lane,
      weight,
      grantedAtMs: now,
      started: false,
      startedAtMs: null,
      startedAt: null,
    };
    this.#reservations.set(held.id, held);
    return Object.freeze({ id: held.id, lane, weight, grantedAtMs: now });
  }

  #blockReason(lane, weight, now) {
    if (this.#closed) return { reason: 'CANCELED', blocked_by: 'CLOSED' };
    const cooling = this.#cooldownRemaining(now);
    if (cooling > 0) {
      return { reason: 'RATE_LIMIT', blocked_by: 'COOLDOWN', cooldown_remaining_ms: cooling };
    }
    if (lane === REST_GATE_LANE.GENERAL && this.#hasPriorityWaiter()) {
      return { reason: 'GLOBAL_BUDGET', blocked_by: 'PRIORITY_WAITER' };
    }
    const globalUsed = this.#usedSum(null) + this.#reservedSum(null);
    if (globalUsed + weight > this.#globalBudget) {
      return { reason: 'GLOBAL_BUDGET', blocked_by: 'GLOBAL_BUDGET' };
    }
    if (lane === REST_GATE_LANE.GENERAL) {
      const generalUsed = this.#usedSum(REST_GATE_LANE.GENERAL)
        + this.#reservedSum(REST_GATE_LANE.GENERAL);
      if (generalUsed + weight > this.#generalBudget) {
        return { reason: 'GENERAL_BUDGET', blocked_by: 'GENERAL_BUDGET' };
      }
    }
    return null;
  }

  #pump(now) {
    if (this.#closed) return;
    this.#prune(now);
    this.#expireCooldown(now);
    // 우선 레인을 먼저 채우고, 같은 레인은 들어온 순서(FIFO)로만 꺼낸다.
    // 각 레인의 head가 예산상 막히면 그 뒤 작업도 건너뛰지 않는다(레인 내 기아 방지).
    for (const lane of [REST_GATE_LANE.PRIORITY, REST_GATE_LANE.GENERAL]) {
      for (;;) {
        const index = this.#waiters.findIndex((waiter) => waiter.lane === lane);
        if (index < 0) break;
        const waiter = this.#waiters[index];
        if (lane === REST_GATE_LANE.GENERAL && this.#hasPriorityWaiter()) break;
        const blocked = this.#blockReason(lane, waiter.weight, now);
        if (blocked !== null) break;
        this.#waiters.splice(index, 1);
        this.#detachWaiter(waiter);
        waiter.resolve({
          ok: true,
          permit: this.#grant(lane, waiter.weight, now),
          waitedMs: this.#elapsed(waiter),
          waitedReason: waiter.reason,
          immediate: false,
        });
      }
    }
    this.#scheduleWake(now);
  }

  #hasPriorityWaiter() {
    return this.#waiters.some((waiter) => waiter.lane === REST_GATE_LANE.PRIORITY);
  }

  #hasSameLaneWaiter(lane) {
    return this.#waiters.some((waiter) => waiter.lane === lane);
  }

  // 같은 레인 head가 대기 중일 때 새 작업이 보고할 사유(실제 예산/cooldown 사유).
  #headWaitReason(lane) {
    const head = this.#waiters.find((waiter) => waiter.lane === lane);
    return head?.reason ?? 'GLOBAL_BUDGET';
  }

  #detachWaiter(waiter) {
    if (waiter.signal && waiter.onAbort) {
      waiter.signal.removeEventListener('abort', waiter.onAbort);
    }
    waiter.signal = null;
    waiter.onAbort = null;
  }

  #elapsed(waiter) {
    return Math.max(0, this.#monoNow() - waiter.queuedAt);
  }

  #usedSum(lane) {
    let total = 0;
    for (const entry of this.#used) {
      if (lane === null || entry.lane === lane) total += entry.weight;
    }
    return total;
  }

  #reservedSum(lane) {
    let total = 0;
    for (const held of this.#reservations.values()) {
      if (lane === null || held.lane === lane) total += held.weight;
    }
    return total;
  }

  #prune(now) {
    const cutoff = now - this.#windowMs;
    while (this.#used.length > 0 && this.#used[0].at <= cutoff) this.#used.shift();
  }

  #cooldownRemaining(now) {
    if (this.#cooldownDeadlineMs === null) return 0;
    return Math.max(0, this.#cooldownDeadlineMs - now);
  }

  #expireCooldown(now) {
    if (this.#cooldownDeadlineMs === null) return;
    if (now < this.#cooldownDeadlineMs) return;
    this.#cooldownDeadlineMs = null;
  }

  // 벽시계 표시는 관측용이다. Date 표현 범위를 넘는 종료 시각은 toISOString RangeError로
  // 런타임을 망가뜨리지 않도록 null로 둔다(대기 길이 자체는 단조 시계로 그대로 적용된다).
  #cooldownWallIso(remainingMs) {
    const wall = this.#wallNow();
    if (!Number.isFinite(wall)) return null;
    const until = wall + remainingMs;
    if (!Number.isFinite(until) || Math.abs(until) > 8_640_000_000_000_000) return null;
    return new Date(until).toISOString();
  }

  // 다음 사건까지 한 번만 깨어난다. 전송 중 permit만 남은 경우에는 settle/release가 pump를
  // 호출하므로 임의 poll을 두지 않는다(대기자가 실제로 막힌 경우에만 예약).
  #scheduleWake(now) {
    this.#clearWakeTimer();
    if (this.#waiters.length === 0) return;
    let earliest = Infinity;
    const cooling = this.#cooldownRemaining(now);
    if (cooling > 0) earliest = Math.min(earliest, cooling);
    for (const entry of this.#used) {
      const expiresIn = entry.at + this.#windowMs - now;
      if (expiresIn > 0) earliest = Math.min(earliest, expiresIn);
    }
    if (!Number.isFinite(earliest)) return;
    this.#wakeTimer = this.#setTimer(() => {
      this.#wakeTimer = null;
      this.#pump(this.#monoNow());
    }, earliest);
  }

  #clearWakeTimer() {
    if (this.#wakeTimer === null) return;
    this.#clearTimer(this.#wakeTimer);
    this.#wakeTimer = null;
  }
}

function normalizeLane(lane) {
  if (lane === REST_GATE_LANE.PRIORITY || lane === REST_GATE_LANE.GENERAL) return lane;
  throw new TypeError('lane must be priority or general');
}

function requireWeight(weight) {
  if (!Number.isSafeInteger(weight) || weight <= 0) {
    throw new TypeError('weight must be a positive safe integer');
  }
  return weight;
}

function nonNegativeWeight(weight) {
  const numeric = Number(weight);
  if (!Number.isFinite(numeric) || numeric < 0) return 0;
  return numeric;
}

function positiveInteger(value, fallback) {
  if (!Number.isSafeInteger(value) || value <= 0) return fallback;
  return value;
}
