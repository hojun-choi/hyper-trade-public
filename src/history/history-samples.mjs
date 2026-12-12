// 이력 표본 reducer.
//
// 이 모듈은 순수 함수다. 파일·DB·로그·시계에 접근하지 않고, 호출자가 넘긴
// 정규화된 이력 체결과 이전 진행 상태만으로 다음 canonical 진행 상태와
// 완료 표본 delta를 계산한다. 저널과 TX는 호출자가 소유한다.
//
// 계약:
//   reduceHistorySamples({prior, fills, covered}) →
//     {progress, completedByDirection:{LONG:[],SHORT:[]}, counters,
//      completedSamples, reason}
//
// completedSamples의 각 표본은 실제 최초 체결 식별(firstFill:{timeMs,tid})과 종료
// 체결 시각(endedTimeMs)을 함께 남긴다. firstFill은 0→비영을 실제 체결로 시작한
// 경우에만 채우며, 관측 위치 채택·플립 스킵처럼 시작을 모르는 주기는 null이다.
// 열린 완전 주기의 firstFill은 statsBoundary.first({time_ms,tid})에 보존해 다음
// 조회 창에서도 완료 표본에 이어 준다. 이전 경계에 first가 없으면 null이다.
//
// 진행 상태와 통계의 경계
// - covered.complete와 covered.provedEnded가 모두 참인 완전 관측만 canonical에 반영한다.
// - 서로 다른 시각의 startPosition(절대 위치)이 이어지지 않으면 그 진행을 제외하고
//   관측 위치부터 다시 추적한다. 같은 시각에 순서를 증명할 수 없으면 보류한다.
// - 보존 절단점이 이전 경계보다 나중이면 열린 표본과 절단점의 같은 시각 묶음을
//   제외한다. 그보다 뒤에 확인한 실제 0 출발만 새 표본으로 센다.
// - 증명된 보존 절단점이 없다면 빈 이력이나 live flat으로 진행 요약과 경계를 바꾸지 않는다.
// - 완료 표본은 0→진입/추가/부분 정리→0 한 주기당 한 번만 집계한다.
// - 완료 후 진행 요약(수량·시작·방향·평균/진입/실현·최초/최대)은 0으로 비우고
//   품질과 경계만 남긴다.
// - 최초 oid 기여분(A)은 그 주기 안에서만 누적하고 완료 시 한 번 확정한다.
// - 플립은 이전 방향을 끝내고 반대편은 flat까지 SKIP_FLIP으로 추적만 한다.
// - 원천 체결 원문은 저장하지 않는다. 경계에는 시각과 그 시각의 식별자만 남긴다.
// - ambiguous/unproved 사슬은 canonical을 전진시키지 않고 이전 진행 상태를 그대로 돌려준다.

import { orderGroup } from './history-order.mjs';
import { abs, add, cmp, dec, div, isZero, maxD, mul, quantity8, quantize, sub, toString as decText } from './decimal.mjs';

const DIRECTIONS = Object.freeze(['LONG', 'SHORT']);
const COMPLETE = 'COMPLETE';
const INCOMPLETE = 'INCOMPLETE';
const SKIP_FLIP = 'SKIP_FLIP';

function reducerError(safeCode, detail) {
  return Object.assign(new Error(detail ?? safeCode), { safeCode });
}

function qty8(value) {
  const text = quantity8(value);
  if (text === null) throw reducerError('HISTORY_QUANTITY_REQUIRED');
  return text;
}

function money18(value) {
  return decText(quantize(value, 18, 'HALF_UP'));
}

function signOf(value) {
  return cmp(value, '0');
}

function directionOf(value) {
  const sign = signOf(value);
  if (sign > 0) return 'LONG';
  if (sign < 0) return 'SHORT';
  return null;
}

function isoOf(timeMs) {
  return new Date(timeMs).toISOString();
}

// 같은 시각의 체결 식별자다. tid·oid 문자열은 자르거나 숫자로 바꾸지 않는다.
function identityOf(fill) {
  return `${fill.timeMs}|${fill.tid}`;
}

function normalizeQuality(value) {
  if (value === COMPLETE || value === INCOMPLETE || value === SKIP_FLIP) return value;
  return INCOMPLETE;
}

// 이전 경계를 읽는다. keys가 없으면 같은 밀리초 형제 체결을 구분할 수 없으므로
// 진행 중 주기가 있는데 경계가 깨져 있으면 조용히 넘기지 않는다.
// first는 열린 주기의 실제 최초 체결 식별을 다음 조회 창으로 넘기는 선택 값이다.
// 값이 있으면 time_ms·tid가 모두 정확해야 하며, 없거나 null이면 미확인으로 둔다.
function readBoundary(raw) {
  if (raw === null || raw === undefined) return null;
  if (typeof raw !== 'object' || Array.isArray(raw)) throw reducerError('HISTORY_BOUNDARY_INVALID');
  const timeMs = Number(raw.time_ms);
  const epoch = Number(raw.epoch);
  if (!Number.isSafeInteger(timeMs) || timeMs < 0) throw reducerError('HISTORY_BOUNDARY_INVALID');
  if (!Number.isSafeInteger(epoch) || epoch < 0) throw reducerError('HISTORY_BOUNDARY_INVALID');
  if (!Array.isArray(raw.keys) || raw.keys.some((key) => typeof key !== 'string')) {
    throw reducerError('HISTORY_BOUNDARY_INVALID');
  }
  let first = null;
  if (raw.first !== null && raw.first !== undefined) {
    if (typeof raw.first !== 'object' || Array.isArray(raw.first)) {
      throw reducerError('HISTORY_BOUNDARY_INVALID');
    }
    const firstTimeMs = Number(raw.first.time_ms);
    if (!Number.isSafeInteger(firstTimeMs) || firstTimeMs < 0) {
      throw reducerError('HISTORY_BOUNDARY_INVALID');
    }
    if (typeof raw.first.tid !== 'string' || raw.first.tid === '') {
      throw reducerError('HISTORY_BOUNDARY_INVALID');
    }
    first = { timeMs: firstTimeMs, tid: raw.first.tid };
  }
  const retentionGap = raw.retention_gap ?? null;
  if (retentionGap !== null && (typeof retentionGap !== 'object' || Array.isArray(retentionGap)
    || typeof retentionGap.excluded !== 'boolean')) {
    throw reducerError('HISTORY_BOUNDARY_INVALID');
  }
  const retentionStartMs = raw.retention_start_ms ?? (retentionGap === null ? null : timeMs);
  if (retentionStartMs !== null && (!Number.isSafeInteger(retentionStartMs) || retentionStartMs < 0)) {
    throw reducerError('HISTORY_BOUNDARY_INVALID');
  }
  return { timeMs, epoch, keys: new Set(raw.keys), first, retentionGap, retentionStartMs };
}

// 이전 진행 상태를 응답 계약 필드로 되돌린다. 변경이 없거나 관측이 증명되지
// 않았을 때 원래 값을 그대로 돌려주기 위한 경로다.
function priorProgress(prior) {
  return {
    statsSignedQty: qty8(prior?.statsSignedQty ?? '0'),
    statsStartedAt: prior?.statsStartedAt ?? null,
    statsDirection: prior?.statsDirection ?? null,
    statsInitialOid: prior?.statsInitialOid ?? null,
    statsInitialQty: qty8(prior?.statsInitialQty ?? '0'),
    statsInitialClosed: prior?.statsInitialClosed === true,
    statsAvgCost: money18(prior?.statsAvgCost ?? '0'),
    statsEntryAmount: money18(prior?.statsEntryAmount ?? '0'),
    statsRealizedGross: money18(prior?.statsRealizedGross ?? '0'),
    statsMaxQty: qty8(prior?.statsMaxQty ?? '0'),
    statsQuality: normalizeQuality(prior?.statsQuality),
    statsBoundary: prior?.statsBoundary ?? null,
  };
}

function emptyResult(prior, reason) {
  return {
    progress: priorProgress(prior),
    completedByDirection: { LONG: [], SHORT: [] },
    counters: zeroCounters(),
    completedSamples: [],
    reason,
  };
}

function createState(prior) {
  const progress = priorProgress(prior);
  const signed = progress.statsSignedQty;
  const direction = progress.statsDirection;
  if (isZero(signed)) {
    if (direction !== null) throw reducerError('HISTORY_DIRECTION_MISMATCH');
  } else {
    if (direction !== 'LONG' && direction !== 'SHORT') throw reducerError('HISTORY_DIRECTION_REQUIRED');
    if ((signOf(signed) > 0) !== (direction === 'LONG')) throw reducerError('HISTORY_DIRECTION_MISMATCH');
  }
  if (progress.statsQuality === COMPLETE && !isZero(signed)) {
    // 진행 중 완전 표본인데 평균 원가나 누적 진입이 없으면 실현손익을 계산할 수 없다.
    if (signOf(progress.statsAvgCost) <= 0 || signOf(progress.statsEntryAmount) <= 0) {
      throw reducerError('HISTORY_AVG_REQUIRED');
    }
  }
  // 열린 주기의 최초 체결 식별은 이전 경계에 보존된 exact 값만 이어받는다.
  const boundary = readBoundary(progress.statsBoundary);
  const firstFill = isZero(signed) ? null : (boundary?.first ?? null);
  return {
    signedQty: signed,
    direction,
    startedAt: progress.statsStartedAt,
    initialOid: progress.statsInitialOid,
    initialQty: progress.statsInitialQty,
    initialClosed: progress.statsInitialClosed,
    avgCost: progress.statsAvgCost,
    entryAmount: progress.statsEntryAmount,
    realizedGross: progress.statsRealizedGross,
    maxQty: progress.statsMaxQty,
    quality: progress.statsQuality,
    firstFill,
  };
}

function isOpen(state) {
  return !isZero(state.signedQty);
}

// 입력 체결을 검증하고 절대 위치 사슬에 필요한 값만 남긴다. qty는 반드시
// canonical 8자리 문자열로 함께 보존해 applyFill이 같은 값을 쓴다.
function prepareFills(fills, coin) {
  if (!Array.isArray(fills)) throw reducerError('HISTORY_FILLS_INVALID');
  return fills.map((fill) => {
    if (!fill || typeof fill !== 'object') throw reducerError('HISTORY_FILL_INVALID');
    if (fill.coin !== coin) throw reducerError('HISTORY_FILL_COIN');
    if (!Number.isSafeInteger(fill.timeMs) || fill.timeMs < 0) throw reducerError('HISTORY_FILL_INVALID');
    if (typeof fill.tid !== 'string' || fill.tid === '') throw reducerError('HISTORY_FILL_INVALID');
    if (fill.side !== 'BUY' && fill.side !== 'SELL') throw reducerError('HISTORY_FILL_INVALID');
    if (typeof fill.price !== 'string' || typeof fill.qty !== 'string'
      || typeof fill.signedQtyBefore !== 'string') {
      throw reducerError('HISTORY_FILL_INVALID');
    }
    const before = qty8(fill.signedQtyBefore);
    const qty = qty8(fill.qty);
    const price = decText(dec(fill.price, 'price'));
    if (signOf(qty) < 0) throw reducerError('HISTORY_FILL_INVALID');
    const delta = fill.side === 'BUY' ? qty : sub('0', qty);
    const after = qty8(add(before, delta));
    const oid = typeof fill.oid === 'string' && fill.oid !== '' ? fill.oid : null;
    return { timeMs: fill.timeMs, tid: fill.tid, oid, price, qty, before, after };
  });
}

// 0에서 시작한 사실이 확인된 새 주기를 연다. 이때만 완료 표본 후보로 센다.
// 이 체결이 주기의 실제 최초 체결이므로 firstFill에 exact 식별을 남긴다.
function startCycle(state, fill, afterSign, afterAbs, counters) {
  state.signedQty = fill.after;
  state.direction = afterSign > 0 ? 'LONG' : 'SHORT';
  state.startedAt = isoOf(fill.timeMs);
  state.initialOid = fill.oid;
  state.initialQty = fill.oid === null ? '0' : qty8(afterAbs);
  state.initialClosed = false;
  state.avgCost = money18(fill.price);
  state.entryAmount = money18(mul(afterAbs, fill.price));
  state.realizedGross = '0';
  state.maxQty = qty8(afterAbs);
  state.quality = COMPLETE;
  state.firstFill = { timeMs: fill.timeMs, tid: fill.tid };
  counters.candidateDelta += 1;
}

// 플립 직후 반대편은 초기 버전에서 표본으로 세지 않는다. flat이 될 때까지
// 위치만 추적하고 A/D·실현손익은 만들지 않는다. 시작 체결을 모르므로 firstFill은 null이다.
function startSkip(state, fill, afterSign, afterAbs) {
  state.signedQty = fill.after;
  state.direction = afterSign > 0 ? 'LONG' : 'SHORT';
  state.startedAt = isoOf(fill.timeMs);
  state.initialOid = null;
  state.initialQty = '0';
  state.initialClosed = false;
  state.avgCost = '0';
  state.entryAmount = '0';
  state.realizedGross = '0';
  state.maxQty = qty8(afterAbs);
  state.quality = SKIP_FLIP;
  state.firstFill = null;
}

// 완료·제외로 주기가 끝나면 진행 요약을 canonical flat 값으로 비운다.
// 품질은 이번 관측의 실제 결과(COMPLETE/INCOMPLETE/…)를 그대로 남긴다.
function closeFlat(state, quality) {
  state.signedQty = '0';
  state.direction = null;
  state.startedAt = null;
  state.initialOid = null;
  state.initialQty = '0';
  state.initialClosed = false;
  state.avgCost = '0';
  state.entryAmount = '0';
  state.realizedGross = '0';
  state.maxQty = '0';
  state.quality = quality;
  state.firstFill = null;
}

// 정리 수량에 대해 평균 원가 대비 gross를 실현한다. 수수료가 섞인 closedPnl은
// 쓰지 않는다. 숏은 평균 진입가에서 되산 가격을 뺀다.
function addRealized(state, settled, price) {
  const entry = state.avgCost;
  const perUnit = state.direction === 'LONG' ? sub(price, entry) : sub(entry, price);
  state.realizedGross = money18(add(state.realizedGross, mul(settled, perUnit)));
}

function recordCompletion(acc, returnPct, initialQty, maxQty) {
  acc.n += 1;
  if (signOf(returnPct) > 0) acc.wins += 1;
  acc.returnSum = add(acc.returnSum, returnPct);
  acc.worst = acc.worst === null ? returnPct : (cmp(returnPct, acc.worst) < 0 ? returnPct : acc.worst);
  acc.initialQty = add(acc.initialQty, initialQty);
  acc.maxQty = add(acc.maxQty, maxQty);
}

// 진행 주기를 끝낸다. 완전 표본이고 최초 oid 기여(A)를 확정할 수 있을 때만
// 완료 delta와 transient sample을 만든다. 완료 후 active 요약은 비운다.
// firstFill은 0→비영을 실제 체결로 시작한 exact 식별만 옮긴다. 시작을 관측하지
// 못한 주기(adopt/flip)는 null이며, completedSamples 단계에서 표본 자체를 만들지
// 않으므로 snapshot·집계값으로 대체하지 않는다. endedTimeMs는 주기를 닫은 체결 시각이다.
function finishCycle(state, acc, samples, settledTimeMs, counters) {
  const direction = state.direction;
  if (direction !== 'LONG' && direction !== 'SHORT') throw reducerError('HISTORY_DIRECTION_REQUIRED');
  const sample = {
    direction,
    startedAt: state.startedAt ?? null,
    settledAt: isoOf(settledTimeMs),
    endedTimeMs: settledTimeMs,
    firstFill: state.firstFill ?? null,
    initialOid: state.initialOid ?? null,
    initialQty: qty8(state.initialQty),
    maxQty: qty8(state.maxQty),
    entryQuote: money18(state.entryAmount),
    realizedGross: money18(state.realizedGross),
    returnPct: null,
  };
  if (state.quality === COMPLETE && sample.initialOid !== null
    && signOf(sample.initialQty) > 0 && signOf(sample.entryQuote) > 0) {
    const returnPct = money18(div(mul(sample.realizedGross, '100'), sample.entryQuote, { scale: 18 }));
    sample.returnPct = returnPct;
    recordCompletion(acc[direction], returnPct, sample.initialQty, sample.maxQty);
    counters.completeDelta += 1;
    samples.push(sample);
    closeFlat(state, COMPLETE);
    return;
  }
  // 플립 스킵은 정책상 제외이므로 별도 누락 계수로 세지 않는다.
  if (state.quality === COMPLETE) counters.excludedDelta += 1;
  closeFlat(state, INCOMPLETE);
}

// 수량이 이어지지 않는 지점에서 관측 위치를 받아들인다. 끊긴 완전 표본을 버리고,
// 비영 잔량은 실제 0까지 불완전하게 추적한다. 열린 불완전 표본은 다시 제외로 세지 않는다.
function adoptObserved(state, startBefore, counters, countExclusion) {
  const hadOpen = isOpen(state);
  const sign = signOf(startBefore);
  const excluded = (hadOpen && state.quality === COMPLETE)
    || (sign !== 0 && !(hadOpen && state.quality === INCOMPLETE));
  state.signedQty = qty8(startBefore);
  state.direction = sign === 0 ? null : directionOf(startBefore);
  state.startedAt = null;
  state.initialOid = null;
  state.initialQty = '0';
  state.initialClosed = false;
  state.avgCost = '0';
  state.entryAmount = '0';
  state.realizedGross = '0';
  state.maxQty = qty8(abs(startBefore));
  state.quality = INCOMPLETE;
  // 관측 위치는 시작 체결이 아니다. exact 최초 체결로 대체하지 않는다.
  state.firstFill = null;
  if (countExclusion && excluded) counters.excludedDelta += 1;
}

function applyFill(state, fill, acc, samples, counters) {
  const beforeSign = signOf(fill.before);
  const afterSign = signOf(fill.after);
  const absBefore = abs(fill.before);
  const absAfter = abs(fill.after);

  if (isZero(fill.qty)) {
    state.maxQty = qty8(maxD(state.maxQty, absAfter));
    return;
  }

  if (!isOpen(state)) {
    if (beforeSign !== 0) throw reducerError('HISTORY_CHAIN_INCONSISTENT');
    if (afterSign === 0) return;
    // 0에서 시작한 새 주기만 완전 표본 후보가 된다.
    startCycle(state, fill, afterSign, absAfter, counters);
    return;
  }

  if (afterSign === 0) {
    // 전체 정리: 잔여 전부를 평균 원가에 대해 실현하고 주기를 끝낸다.
    if (state.quality === COMPLETE) addRealized(state, absBefore, fill.price);
    state.signedQty = '0';
    finishCycle(state, acc, samples, fill.timeMs, counters);
    return;
  }

  if (afterSign !== beforeSign) {
    // 플립: 이전 방향은 abs(before) 전부가 정리되고 반대편 잔여는 스킵한다.
    if (state.quality === COMPLETE) addRealized(state, absBefore, fill.price);
    finishCycle(state, acc, samples, fill.timeMs, counters);
    startSkip(state, fill, afterSign, absAfter);
    return;
  }

  if (state.quality === COMPLETE) {
    if (cmp(absAfter, absBefore) > 0) {
      // 추가 진입: 현재 잔여 기준가와 이번 체결가를 수량 가중평균한다.
      const added = sub(absAfter, absBefore);
      const nextBasis = add(mul(absBefore, state.avgCost), mul(added, fill.price));
      state.avgCost = money18(div(nextBasis, absAfter, { scale: 18 }));
      state.entryAmount = money18(add(state.entryAmount, mul(added, fill.price)));
      if (!state.initialClosed && state.initialOid !== null && fill.oid === state.initialOid) {
        // 최초 oid가 낸 진입 체결량만 그 주기의 A에 더한다.
        state.initialQty = qty8(add(state.initialQty, added));
      }
    } else {
      // 부분 정리: 평균 원가는 유지하고 정리 수량만 실현한다.
      addRealized(state, sub(absBefore, absAfter), fill.price);
    }
  }
  state.signedQty = fill.after;
  state.maxQty = qty8(maxD(state.maxQty, absAfter));
}

function buildCompletedItem(acc) {
  if (acc.n === 0) return null;
  return {
    n: acc.n,
    wins: acc.wins,
    returnDelta: money18(acc.returnSum),
    worst: money18(acc.worst),
    initialQtyDelta: qty8(acc.initialQty),
    maxQtyDelta: qty8(acc.maxQty),
  };
}

function emptyAccumulator() {
  return { n: 0, wins: 0, returnSum: '0', worst: null, initialQty: '0', maxQty: '0' };
}

function zeroCounters() {
  return {
    observedAllDelta: 0,
    observedDelta: 0,
    supportedDelta: 0,
    overflowDelta: 0,
    candidateDelta: 0,
    completeDelta: 0,
    excludedDelta: 0,
  };
}

// 경계에는 중복 제거용 (time,keys)와 함께, 아직 열려 있는 완전 주기의 exact 최초
// 체결(first)을 다음 조회 창까지 보존한다. first는 시작을 실제 체결로 관측한
// 경우에만 채우고, 주기가 닫히면 null로 지운다.
function boundaryFirst(state) {
  if (!isOpen(state) || state.quality !== COMPLETE || state.firstFill === null) return null;
  return { time_ms: state.firstFill.timeMs, tid: state.firstFill.tid };
}

function buildProgress(state, boundary) {
  return {
    statsSignedQty: qty8(state.signedQty),
    statsStartedAt: state.startedAt ?? null,
    statsDirection: state.direction ?? null,
    statsInitialOid: state.initialOid ?? null,
    statsInitialQty: qty8(state.initialQty),
    statsInitialClosed: state.initialClosed === true,
    statsAvgCost: money18(state.avgCost),
    statsEntryAmount: money18(state.entryAmount),
    statsRealizedGross: money18(state.realizedGross),
    statsMaxQty: qty8(state.maxQty),
    statsQuality: state.quality,
    statsBoundary: boundary,
  };
}

// 앞 시각의 끝 수량에는 그 시각 안의 모든 체결 순서를 확정할 필요가 없다. 각 체결을
// 원문 부호 수량 사이의 간선으로 놓으면, 한 연결 성분의 진입·진출 차이로 가능한 끝점을 증명한다.
function rawGroupEndpoints(group) {
  const nodes = new Map();
  const node = qty => {
    if (!nodes.has(qty)) nodes.set(qty, { balance: 0, adjacent: new Set() });
    return nodes.get(qty);
  };
  for (const { before, after } of group) {
    const from = node(before);
    const to = node(after);
    from.balance += 1;
    to.balance -= 1;
    from.adjacent.add(after);
    to.adjacent.add(before);
  }
  let start = null;
  let end = null;
  for (const [qty, { balance }] of nodes) {
    if (balance === 0) continue;
    if (balance === 1 && start === null) start = qty;
    else if (balance === -1 && end === null) end = qty;
    else return null;
  }
  if ((start === null) !== (end === null)) return null;
  const seen = new Set([group[0].before]);
  const pending = [...seen];
  while (pending.length > 0) {
    for (const qty of nodes.get(pending.pop()).adjacent) {
      if (seen.has(qty)) continue;
      seen.add(qty);
      pending.push(qty);
    }
  }
  return seen.size === nodes.size ? { start, end, quantities: seen } : null;
}

function acceptsRawStart(endpoints, qty) {
  return endpoints !== null && (endpoints.start === null ? endpoints.quantities.has(qty) : endpoints.start === qty);
}

function rawBoundaryQuantities(endpoints, from = null, backwards = false) {
  if (endpoints === null) return new Set();
  const input = backwards ? endpoints.end : endpoints.start;
  const output = backwards ? endpoints.start : endpoints.end;
  if (input !== null) return from === null || from.has(input) ? new Set([output]) : new Set();
  return from === null ? endpoints.quantities : new Set([...from].filter(qty => endpoints.quantities.has(qty)));
}

// 관측한 시작이나 종료 쌍을 통과하는 대상 주기의 체결 순서만 유일해야 한다. 대상의
// 시작 전·종료 후 순서는 표본에 합치지 않는다. 종료가 다른 밀리초면 대상은 이 묶음 끝까지 열려야 한다.
function witnessedCyclePath(group, start, direction, closeFill, opening = null, endAllowed = null, observedEndQty = null) {
  const inferClose = endAllowed !== null;
  const closing = closeFill === null ? null : group.find(({ fill, after }) => fill.timeMs === closeFill.timeMs
    && fill.tid === closeFill.tid && cmp(after, '0') !== direction);
  if (closeFill !== null && !closing) return null;
  const outgoing = new Map();
  for (const edge of group) {
    if (opening === null && !inferClose && edge !== closing && cmp(edge.after, '0') !== direction) continue;
    if (!outgoing.has(edge.before)) outgoing.set(edge.before, []);
    outgoing.get(edge.before).push(edge);
  }
  const path = [];
  const used = new Set();
  const stack = [{ edge: null, choices: outgoing.get(start) ?? [], index: 0, cycleStart: opening === null ? 0 : null }];
  let proven = null;
  const accept = target => {
    if (proven !== null && (proven.length !== target.length || proven.some((one, index) => one !== target[index]))) return false;
    proven ??= target;
    return true;
  };
  let budget = 32_768;
  while (stack.length > 0) {
    if (--budget < 0) return null;
    const frame = stack.at(-1);
    const edge = frame.choices[frame.index++];
    if (!edge) {
      if (observedEndQty === null && closing === null && path.length === group.length && frame.cycleStart !== null
        && (!inferClose || endAllowed.has(frame.edge?.after ?? start)) && !accept(path.slice(frame.cycleStart))) return null;
      stack.pop();
      if (frame.edge !== null) {
        used.delete(frame.edge);
        path.pop();
      }
      continue;
    }
    if (used.has(edge)) continue;
    if (edge === closing || (inferClose && frame.cycleStart !== null && cmp(edge.after, '0') !== direction)) {
      if (frame.cycleStart === null) continue;
      budget -= group.length;
      if (budget < 0) return null;
      const remainder = group.filter(one => one !== edge && !used.has(one));
      const suffix = remainder.length === 0 ? null : rawGroupEndpoints(remainder);
      if (remainder.length !== 0 && !acceptsRawStart(suffix, edge.after)) continue;
      const endQty = suffix?.end ?? edge.after;
      if (inferClose && !endAllowed.has(endQty)) continue;
      if (observedEndQty !== null && edge.after !== observedEndQty && !suffix?.quantities.has(observedEndQty)) continue;
      if (!accept([...path.slice(frame.cycleStart), edge])) return null;
      continue;
    }
    if (frame.cycleStart !== null && cmp(edge.after, '0') !== direction) continue;
    const cycleStart = edge === opening ? path.length : frame.cycleStart;
    used.add(edge);
    path.push(edge);
    stack.push({ edge, choices: outgoing.get(edge.after) ?? [], index: 0, cycleStart });
  }
  return proven;
}

// 정상 사슬의 끝 수량으로 시작점을 먼저 좁히면, 누락된 청산도 앞 주기 체결로 가릴 수 있다.
// 앞 관측이 허용한 모든 시작점에서 정확한 최초 체결과 아직 열린 경로를 별도로 검사한다.
function missingTargetExitFits({ times, byTime, firstIndex, first, firstGroup, possibleStarts, ends, endObservation, held }) {
  const direction = cmp(first.after, '0');
  let starts = possibleStarts ?? new Set(firstGroup.map(edge => edge.before));
  let budget = 32_768;
  for (let index = firstIndex; index < times.length && starts.size > 0; index += 1) {
    const initial = index === firstIndex;
    const group = initial ? firstGroup : byTime.get(times[index]);
    const observedEnd = times[index] === endObservation.timeMs ? endObservation.qty : null;
    const heldHere = times[index] === held?.timeMs ? held.qty : null;
    const allowedAfter = ends.get(index);
    const next = new Set();
    const outgoing = new Map();
    const outsideDirection = qty => cmp(qty, '0') !== direction;
    const canContinue = qty => observedEnd !== null || allowedAfter.has(qty);
    for (const edge of group) {
      if (!outgoing.has(edge.before)) outgoing.set(edge.before, []);
      outgoing.get(edge.before).push(edge);
    }
    const canStartOutside = [...outgoing.keys()].some(outsideDirection);
    for (const start of starts) {
      const stack = [{ qty: start, edge: null, open: !initial, sawHeld: heldHere === null || start === heldHere, index: 0 }];
      const used = new Set();
      while (stack.length > 0) {
        if (--budget < 0) return true;
        const frame = stack.at(-1);
        if (frame.index === 0 && frame.open) {
          if (used.size === group.length) {
            if (frame.sawHeld && (observedEnd !== null || [...allowedAfter].some(outsideDirection))) return true;
            if (frame.sawHeld) next.add(frame.qty);
          } else if (canStartOutside) {
            budget -= group.length;
            if (budget < 0) return true;
            const remainder = rawGroupEndpoints(group.filter(edge => !used.has(edge)));
            // 누락 뒤의 원문 사슬은 한 수량으로 돌아올 필요가 없다. 실제 0을 지나는지도 별도로 본다.
            if (remainder !== null && (observedEnd === null || remainder.quantities.has(observedEnd))
              && (frame.sawHeld || remainder.quantities.has(heldHere))
              && (remainder.start === null ? [...remainder.quantities].some(qty => outsideDirection(qty) && canContinue(qty))
                : outsideDirection(remainder.start) && canContinue(remainder.end))) return true;
          }
        }
        const edge = outgoing.get(frame.qty)?.[frame.index++];
        if (edge === undefined) {
          stack.pop();
          if (frame.edge !== null) used.delete(frame.edge);
        } else if (!used.has(edge) && (!frame.open || cmp(edge.after, '0') === direction)) {
          used.add(edge);
          stack.push({ qty: edge.after, edge, open: frame.open || edge === first, sawHeld: frame.sawHeld || edge.after === heldHere, index: 0 });
        }
      }
    }
    starts = next;
  }
  return false;
}

// 같은 밀리초 관측을 통과하는 원문 사슬만 비교한다. 방문자는 관측과 대상의 관계만 판정한다.
function visitObservedCuts(group, qty, { allowedStart = null, allowedEnd = null, opening = null, latest = false }, visit) {
  const endpoints = rawGroupEndpoints(group);
  if (endpoints === null) return false;
  const starts = endpoints.start === null ? [...endpoints.quantities] : [endpoints.start];
  const openingIndex = opening === null ? null : group.findIndex(({ fill }) => fill.tid === opening.tid);
  if (openingIndex === -1) return false;
  const outgoing = new Map();
  for (const edge of group) {
    if (!outgoing.has(edge.before)) outgoing.set(edge.before, []);
    outgoing.get(edge.before).push(edge);
  }
  let budget = 32_768;
  let seenCut = false;
  for (const start of starts) {
    if (allowedStart !== null && !allowedStart.has(start)) continue;
    if (allowedEnd !== null && !allowedEnd.has(endpoints.end ?? start)) continue;
    const stack = [{ qty: start, edge: null, index: 0 }];
    const used = new Set();
    const path = [];
    while (stack.length > 0) {
      if (--budget < 0) return false;
      const frame = stack.at(-1);
      if (path.length === group.length) {
        const openAt = openingIndex === null ? null : path.indexOf(group[openingIndex]);
        const from = latest ? openAt ?? path.length : 0;
        const through = latest ? 0 : path.length;
        for (let index = from; latest ? index >= through : index <= through; index += latest ? -1 : 1) {
          if ((index === 0 ? start : path[index - 1].after) !== qty) continue;
          budget -= group.length;
          if (budget < 0 || !visit(path, index, start)) return false;
          seenCut = true;
          if (latest) break;
        }
      }
      const edge = path.length === group.length ? null : outgoing.get(frame.qty)?.[frame.index++];
      if (!edge) {
        stack.pop();
        if (frame.edge) { used.delete(frame.edge); path.pop(); }
      } else if (!used.has(edge)) {
        used.add(edge);
        path.push(edge);
        stack.push({ qty: edge.after, edge, index: 0 });
      }
    }
  }
  return seenCut;
}

function fillsAfterOpeningFlat(group, { allowedEnd, opening = null }) {
  let after = null;
  const verified = visitObservedCuts(group, '0', { allowedEnd, opening, latest: true }, (path, index) => {
    const suffix = path.slice(index);
    if (after !== null && (after.size !== suffix.length || suffix.some(edge => !after.has(edge)))) return false;
    after ??= new Set(suffix);
    return true;
  });
  return verified ? group.filter(edge => after.has(edge)) : null;
}

// 보유 관측 시각에 체결이 있으면 그 묶음 전체의 시작 후보를 남기고, 관측 수량과
// 연결될 수 있는 시작점만 앞 시각으로 넘긴다. 실제 절단의 유일성은 양쪽을 좁힌 뒤 확인한다.
function endsBeforeObservedHold(groups, times, flatAt, heldAt, heldQty) {
  let allowed = new Set([heldQty]);
  for (let index = times.length - 1; index >= 0 && times[index] > flatAt; index -= 1) {
    const time = times[index];
    if (time > heldAt) continue;
    const endpoints = rawGroupEndpoints(groups.get(time));
    if (time === heldAt && !endpoints?.quantities.has(heldQty)) return new Set();
    allowed = rawBoundaryQuantities(endpoints, time === heldAt ? null : allowed, true);
    if (allowed.size === 0) return allowed;
  }
  return allowed;
}

// 검사된 비영 REST 잔량에서 거꾸로 가며, 그 열린 주기의 실제 0 출발만 찾는다.
export function locatePositionOpening(fills, { flatAt, heldAt, heldQty }) {
  const groups = new Map();
  const sign = cmp(heldQty, '0');
  if (sign === 0) return null;
  for (const fill of fills) {
    if (fill.timeMs < flatAt || fill.timeMs > heldAt) continue;
    const before = decText(dec(fill.signedQtyBefore));
    const after = decText(add(before, fill.side === 'BUY' ? fill.qty : sub('0', fill.qty)));
    if (!groups.has(fill.timeMs)) groups.set(fill.timeMs, []);
    groups.get(fill.timeMs).push({ fill, before, after });
  }
  const times = [...groups.keys()].sort((a, b) => a - b);
  const held = decText(dec(heldQty));
  const allowedFromHeld = endsBeforeObservedHold(groups, times, flatAt, heldAt, held);
  const starts = new Map();
  let possible = new Set(['0']);
  const priorTimes = times.filter(time => time < heldAt);
  for (const time of priorTimes) {
    if (time === flatAt) {
      const after = fillsAfterOpeningFlat(groups.get(time), { allowedEnd: allowedFromHeld });
      if (after === null) return null;
      groups.set(time, after);
      if (groups.get(time).length === 0) continue;
    }
    const endpoints = rawGroupEndpoints(groups.get(time));
    if (endpoints === null) return null;
    const accepted = new Set([...possible].filter(qty => acceptsRawStart(endpoints, qty)));
    if (accepted.size === 0) return null;
    starts.set(time, accepted);
    possible = endpoints.end === null ? accepted : new Set([endpoints.end]);
  }
  priorTimes.reverse();
  const traceEarlier = start => {
    let qty = start;
    for (const time of priorTimes) {
      if (groups.get(time).length === 0) continue;
      const reversed = groups.get(time).map(({ fill, before, after }) => ({ fill, before: after, after: before }));
      const path = witnessedCyclePath(reversed, qty, sign, null, null, starts.get(time));
      if (!path?.length) return null;
      const last = path.at(-1);
      qty = last.after;
      if (isZero(qty)) return last.fill;
      if (cmp(qty, '0') !== sign) return null;
    }
    return null;
  };
  const heldGroup = groups.get(heldAt);
  let first = heldGroup === undefined && possible.has(held) ? traceEarlier(held) : null;
  if (heldGroup !== undefined) {
    const earlier = new Map();
    const verified = visitObservedCuts(heldGroup, held, { allowedStart: possible }, (path, index, start) => {
      let one = null;
      for (let i = index - 1; i >= 0; i -= 1) {
        const edge = path[i];
        if (isZero(edge.before)) { one = edge.fill; break; }
        if (cmp(edge.before, '0') !== sign) return false;
      }
      if (one === null) {
        if (!earlier.has(start)) earlier.set(start, traceEarlier(start));
        one = earlier.get(start);
      }
      if (one === null || (first !== null && (first.timeMs !== one.timeMs || first.tid !== one.tid))) return false;
      first ??= one;
      return true;
    });
    if (!verified) return null;
  }
  return first === null ? null : { timeMs: first.timeMs, tid: first.tid };
}

// 주소 전체 통계와 분리해 최초 체결부터 같은 주기의 첫 종료까지만 기존 사슬·수익률 규칙을 적용한다.
export function recoverExactCompletedSample({ coin, fills, covered, firstFill, confirmedFlatAt = null, confirmedCloseFill = null,
  confirmedFlatEnd = false, flatEndAt = null, openingPosition = null, closingPosition = null }) {
  if (covered?.complete !== true || covered?.provedEnded !== true || !firstFill) return null;
  if (confirmedCloseFill === null && closingPosition?.truncated === true) return null;
  const endObservation = confirmedCloseFill === null && (confirmedFlatEnd ? { timeMs: flatEndAt, qty: '0' }
    : typeof closingPosition?.qty === 'string' && Number.isSafeInteger(closingPosition.timeMs)
      ? { timeMs: closingPosition.timeMs, qty: decText(dec(closingPosition.qty)) } : null);
  const held = openingPosition?.heldQtyTruncated !== true && Number.isSafeInteger(openingPosition?.heldAt)
    && typeof openingPosition?.heldQty === 'string' ? { timeMs: openingPosition.heldAt, qty: decText(dec(openingPosition.heldQty)) } : null;
  const prepared = prepareFills(fills, coin);
  const raw = new Map(fills.map(fill => [identityOf(fill), fill]));
  if (raw.size !== fills.length) return null;
  const byTime = new Map();
  for (const fill of prepared) {
    const wire = raw.get(identityOf(fill));
    const before = decText(dec(wire.signedQtyBefore, 'signedQtyBefore'));
    const after = decText(add(before, wire.side === 'BUY' ? wire.qty : sub('0', wire.qty)));
    if (!byTime.has(fill.timeMs)) byTime.set(fill.timeMs, []);
    byTime.get(fill.timeMs).push({ fill, before, after });
  }
  const lookupTimes = [...byTime.keys()].sort((a, b) => a - b);
  const originalFirstGroup = byTime.get(firstFill.timeMs);
  if (confirmedFlatAt === firstFill.timeMs && byTime.has(confirmedFlatAt)) {
    let allowedEnd = null;
    if (openingPosition?.flatAt === confirmedFlatAt && openingPosition.heldAt > confirmedFlatAt
      && typeof openingPosition.heldQty === 'string' && openingPosition.heldQtyTruncated !== true) {
      allowedEnd = endsBeforeObservedHold(byTime, lookupTimes, confirmedFlatAt, openingPosition.heldAt,
        decText(dec(openingPosition.heldQty)));
    } else {
      // 보유 스냅샷이 없어도 뒤 밀리초의 수량 연결은 같은 밀리초 앞 주기의 순서를 제한한다.
      for (let index = lookupTimes.length - 1; lookupTimes[index] > confirmedFlatAt; index -= 1) {
        const at = lookupTimes[index];
        const endpoints = rawGroupEndpoints(byTime.get(at));
        if (endObservation && at === endObservation.timeMs && !endpoints?.quantities.has(endObservation.qty)) return null;
        allowedEnd = rawBoundaryQuantities(endpoints, allowedEnd, true);
        if (allowedEnd.size === 0) return null;
      }
    }
    const after = fillsAfterOpeningFlat(byTime.get(confirmedFlatAt), { allowedEnd, opening: firstFill });
    if (after === null) return null;
    byTime.set(confirmedFlatAt, after);
  }
  const firstGroup = byTime.get(firstFill.timeMs);
  const first = firstGroup?.find(({ fill }) => fill.tid === firstFill.tid);
  if (!first || !isZero(first.before)) return null;
  if (endObservation && cmp(endObservation.qty, '0') === cmp(first.after, '0')) return null;
  const times = [...byTime.keys()].sort((a, b) => a - b);
  const firstIndex = times.indexOf(firstFill.timeMs);
  const flatAt = Number.isSafeInteger(confirmedFlatAt) && confirmedFlatAt <= firstFill.timeMs ? confirmedFlatAt : null;
  let possible = null;
  for (const at of times.slice(0, firstIndex)) {
    // 더 뒤에서 권위 실제 0을 별도로 확인했다면 그 이전 단절은 이번 시작점을 오염시키지 않는다.
    if (flatAt !== null && at < flatAt) continue;
    if (possible === null && flatAt !== null && at > flatAt) possible = new Set(['0']);
    const endpoints = rawGroupEndpoints(byTime.get(at));
    if (!endpoints || (at === flatAt && !endpoints.quantities.has('0'))) return null;
    const starts = endpoints.start === null ? endpoints.quantities : new Set([endpoints.start]);
    const accepted = possible === null ? starts : new Set([...starts].filter(qty => possible.has(qty)));
    if (accepted.size === 0) return null;
    // 끝점이 여러 개인 왕복도 연속한 두 묶음의 가능한 수량을 교차하면 하나로 좁힐 수 있다.
    possible = endpoints.end === null ? accepted : new Set([endpoints.end]);
  }
  if (flatAt !== null && flatAt > (times[firstIndex - 1] ?? -1)) possible = new Set(['0']);
  const possibleBeforeCompletion = flatAt === firstFill.timeMs ? null : possible;
  const firstEndpoints = rawGroupEndpoints(firstGroup);
  if (possible !== null) {
    possible = new Set([...possible].filter(qty => acceptsRawStart(firstEndpoints, qty)));
    if (possible.size === 0) return null;
  }
  const ends = new Map();
  if (endObservation) {
    // 뒤 묶음의 실제 0 제약을 시작점 판정에도 사용한다. 뒤 이웃 손익은 대상에 합치지 않는다.
    let allowed = new Set([endObservation.qty]);
    for (let index = times.length - 1; index >= firstIndex; index -= 1) {
      const at = times[index];
      const endpoints = rawGroupEndpoints(byTime.get(at));
      if (endpoints === null) return null;
      if (at === endObservation.timeMs) {
        if (!endpoints.quantities.has(endObservation.qty)) return null;
        // 밀리초 안의 관측값은 그 묶음의 마지막 수량이 아니다.
        if (index === times.length - 1) allowed = endpoints.end === null ? endpoints.quantities : new Set([endpoints.end]);
      }
      if (held?.timeMs === at && !endpoints.quantities.has(held.qty)) return null;
      if (held && at < held.timeMs && held.timeMs < (times[index + 1] ?? endObservation.timeMs)) {
        if (!allowed.has(held.qty)) return null;
        allowed = new Set([held.qty]);
      }
      ends.set(index, allowed);
      allowed = endpoints.end === null ? new Set([...endpoints.quantities].filter(qty => allowed.has(qty)))
        : allowed.has(endpoints.end) ? new Set([endpoints.start]) : new Set();
      if (allowed.size === 0) return null;
    }
    possible = possible === null ? allowed : new Set([...possible].filter(qty => allowed.has(qty)));
    if (possible.size === 0) return null;
    if (missingTargetExitFits({ times, byTime, firstIndex, first, firstGroup: originalFirstGroup,
      possibleStarts: possibleBeforeCompletion, ends, endObservation, held })) return null;
  }
  const priorProved = possible?.size === 1;
  let start = priorProved ? possible.values().next().value : null;
  if (start === null && firstEndpoints) {
    if (firstEndpoints.start !== null && (possible === null || possible.has(firstEndpoints.start))) start = firstEndpoints.start;
    if (start === null && firstEndpoints.start === null && firstIndex + 1 < times.length) {
      // 앞 수량을 조회창에서 얻지 못한 원형 묶음은, 같은 수량으로 이어지는 다음 확정 단면만 기준으로 삼는다.
      const nextStart = rawGroupEndpoints(byTime.get(times[firstIndex + 1]))?.start ?? null;
      if (firstEndpoints.quantities.has(nextStart) && (possible === null || possible.has(nextStart))) start = nextStart;
    }
  }
  // 이전 관측의 연결을 증명하지 못한 경우, 대상 시각에 남은 이웃 체결로 빈 앞 구간을 채우지 않는다.
  if (start === null || !acceptsRawStart(firstEndpoints, start)) return null;
  const firstStart = start;
  const state = createState(null);
  const acc = { LONG: emptyAccumulator(), SHORT: emptyAccumulator() };
  const samples = [];
  const counters = zeroCounters();
  let rawQty = '0';
  let completedBy = null;
  const withClose = sample => ({ ...sample, closeFill: { timeMs: completedBy.timeMs, tid: completedBy.tid } });
  const applyExact = ({ fill, before, after }) => {
    if (before !== rawQty || cmp(before, state.signedQty) !== 0) return false;
    const count = samples.length;
    rawQty = after;
    // 주기의 귀속과 손익 계산은 같은 원문 수량 사슬을 쓴다. 절사한 A·D만 표본으로 내보낸다.
    applyFill(state, { ...fill, before, after, qty: decText(abs(sub(after, before))) }, acc, samples, counters);
    if (samples.length !== count) completedBy = fill;
    return true;
  };
  const witnessedSample = (group, groupStart, direction, opening = null, closing = confirmedCloseFill) => {
    const prefix = witnessedCyclePath(group, groupStart, direction, closing, opening);
    if (!prefix) return null;
    for (const entry of prefix) if (!applyExact(entry)) return null;
    const sample = samples.length === 1 ? samples[0] : null;
    return sample?.firstFill?.timeMs === firstFill.timeMs && sample.firstFill.tid === firstFill.tid
      && completedBy?.timeMs === closing.timeMs && completedBy.tid === closing.tid
      && cmp(rawQty, '0') !== direction ? withClose(sample) : null;
  };
  if (confirmedCloseFill?.timeMs === firstFill.timeMs) {
    // 대상보다 먼저 시작·종료한 이웃이 있을 수 있다. 첫 체결을 해당 시각의 첫 사건으로 고정하지 않는다.
    return priorProved ? witnessedSample(firstGroup, firstStart, cmp(first.after, '0'), first) : null;
  }
  if (endObservation) {
    if (!priorProved) return null;
    const sign = cmp(first.after, '0');
    for (let index = firstIndex; index < times.length; index += 1) {
      const initialGroup = index === firstIndex;
      const observedEndQty = times[index] === endObservation.timeMs ? endObservation.qty : null;
      const path = witnessedCyclePath(byTime.get(times[index]), initialGroup ? firstStart : rawQty, sign, null,
        initialGroup ? first : null, ends.get(index), observedEndQty);
      if (!path) return null;
      for (const entry of path) if (!applyExact(entry)) return null;
      if (samples.length > 0) return samples.length === 1 && samples[0].firstFill?.tid === firstFill.tid ? withClose(samples[0]) : null;
    }
    return null;
  }
  if (confirmedCloseFill === null && priorProved && isZero(firstStart)) {
    const sign = cmp(first.after, '0');
    const ends = firstGroup.filter(({ after }) => cmp(after, '0') !== sign);
    // 시작도 같은 밀리초면 대상 외 0 출발을 배제한다. 실제 원문 순서가 하나일 때만 쓴다.
    if (ends.length === 1 && isZero(ends[0].after)
      && firstGroup.every(edge => edge === first || cmp(edge.before, '0') === sign)) {
      return witnessedSample(firstGroup, firstStart, sign, first, ends[0].fill);
    }
  }
  let initial = [];
  let nextIndex = firstIndex;
  if (confirmedCloseFill?.timeMs > firstFill.timeMs) {
    const opening = witnessedCyclePath(firstGroup, firstStart, cmp(first.after, '0'), null, first);
    if (!opening) return null;
    for (const entry of opening) if (!applyExact(entry)) return null;
    nextIndex += 1;
  } else {
    initial = [...firstGroup];
    while (cmp(start, '0') !== 0) {
      const matches = initial.filter(entry => cmp(entry.before, start) === 0);
      if (matches.length !== 1) return null;
      initial.splice(initial.indexOf(matches[0]), 1);
      start = matches[0].after;
    }
    if (!applyExact(first)) return null;
  }
  const openingSign = cmp(rawQty, '0');
  for (let index = nextIndex; index < times.length; index += 1) {
    const firstMs = index === firstIndex;
    const group = byTime.get(times[index]);
    const groupStart = firstMs ? firstStart : rawQty;
    if (!acceptsRawStart(firstMs ? firstEndpoints : rawGroupEndpoints(group), groupStart)) return null;
    const pending = firstMs ? initial.filter(entry => entry !== first) : [...group];
    if (confirmedCloseFill?.timeMs === times[index]) {
      return witnessedSample(pending, rawQty, openingSign);
    }
    // 종료 WS 신원이 없어도 전부 기존 방향에서 출발하고 끝이 실제 0 하나뿐이면
    // 같은 밀리초에서 뒤 주기의 청산으로 바꿀 수 없다. 증감이 먼저인 유일한 경로만 쓴다.
    if (!firstMs && !confirmedCloseFill && pending.every(({ before }) => cmp(before, '0') === openingSign)) {
      const ends = pending.filter(({ after }) => cmp(after, '0') !== openingSign);
      if (ends.length === 1 && isZero(ends[0].after)) return witnessedSample(pending, rawQty, openingSign, null, ends[0].fill);
    }
    if (!firstMs && pending.every(({ after }) => cmp(after, '0') === openingSign)) {
      // 같은 방향 안에서 시작 수량으로 돌아오는 증감도 실제 청산은 아니다.
      // 전체 묶음을 연결하는 대상 체결 순서가 유일할 때에만 원가와 손익에 넣는다.
      const openPath = witnessedCyclePath(pending, rawQty, openingSign, null);
      if (!openPath) return null;
      for (const entry of openPath) if (!applyExact(entry)) return null;
      continue;
    }
    while (pending.length > 0) {
      // 해당 주기의 첫 종료가 입증되면 같은 시각 뒤에 시작한 다른 주기까지 정렬할 필요가 없다.
      const matching = pending.filter(entry => entry.before === rawQty);
      const selected = matching.length === 1 ? matching[0] : null;
      if (!selected) return null;
      // 같은 수량의 이웃 진입·청산만 남아도 원문 사슬이 주기 종료처럼 보일 수 있다.
      if (pending.some(entry => entry !== selected && entry.after === rawQty)) return null;
      pending.splice(pending.indexOf(selected), 1);
      if (!applyExact(selected)) return null;
      if (samples.length > 0) {
        const sample = samples[0];
        // 대상이 첫 시각 안에서 끝났다면 그 묶음 자체를 앞 수량의 독립 증명으로 쓸 수 없다.
        const suffix = pending.length === 0 || acceptsRawStart(rawGroupEndpoints(pending), rawQty);
        return suffix && completedBy === selected.fill && !confirmedCloseFill && (!firstMs || priorProved) && cmp(rawQty, '0') !== openingSign
           && sample.firstFill?.timeMs === firstFill.timeMs && sample.firstFill?.tid === firstFill.tid ? withClose(sample) : null;
      }
      if (!isOpen(state) || state.firstFill?.timeMs !== firstFill.timeMs || state.firstFill?.tid !== firstFill.tid) return null;
    }
  }
  return null;
}

export function reduceHistorySamples({ prior = null, fills = [], covered = null } = {}) {
  const coin = prior?.coin ?? (Array.isArray(fills) ? fills[0]?.coin : null) ?? null;
  const proved = covered !== null
    && covered.complete === true
    && covered.provedEnded === true;

  // 완전 관측이 증명되지 않으면 어떤 통계도 반영하지 않는다.
  if (!proved) return emptyResult(prior, 'COVERAGE_UNPROVED');

  const retentionStartMs = covered.retentionStartMs ?? null;
  const observedRetentionStartMs = covered.observedRetentionStartMs ?? retentionStartMs;
  if ([retentionStartMs, observedRetentionStartMs].some(time => time !== null && (!Number.isSafeInteger(time) || time < 0))) {
    throw reducerError('HISTORY_RETENTION_START_INVALID');
  }
  const checkpoint = readBoundary(prior?.statsBoundary ?? null);
  // 절단 관측만 저장한 빈 경계는 같은 시각의 신규 체결이나 잔량 연결을 제한하지 않는다.
  const priorBoundary = checkpoint?.timeMs === 0 && checkpoint.keys.size === 0 && checkpoint.retentionGap === null
    && checkpoint.retentionStartMs !== null ? null : checkpoint;
  const priorGap = priorBoundary?.retentionGap ?? null;
  const startsRetentionGap = retentionStartMs !== null
    && (priorBoundary === null || retentionStartMs > priorBoundary.timeMs);
  const priorRetentionStartMs = checkpoint?.retentionStartMs ?? null;
  const latestRetentionStartMs = observedRetentionStartMs === null
    ? priorRetentionStartMs : Math.max(priorRetentionStartMs ?? 0, observedRetentionStartMs);
  const state = createState(prior);
  if (isOpen(state) && priorBoundary === null) {
    // 진행 중 주기의 중복 제거 기준이 없으면 다시 적용할 수 없다.
    throw reducerError('HISTORY_BOUNDARY_REQUIRED');
  }

  // 이전 경계와 겹치는 체결은 (time,tid) 식별자로 제거한다. 시각만으로 자르지
  // 않으며, 남은 체결 중 같은 식별자의 중복도 한 번만 센다.
  const prepared = prepareFills(fills, coin);
  const seen = new Set();
  const fresh = [];
  const cutoffFills = [];
  for (const fill of prepared) {
    if (priorBoundary !== null) {
      if (fill.timeMs < priorBoundary.timeMs) continue;
      if (fill.timeMs === priorBoundary.timeMs) {
        if (priorGap !== null || priorBoundary.keys.has(fill.tid)) continue;
        // 이미 반영한 경계와 절단점이 겹치면 새 형제가 기존 체결 뒤에 이어지는지 증명할 수 없다.
        if (fill.timeMs === retentionStartMs) return emptyResult(prior, 'CHAIN_UNCONFIRMED');
      }
    }
    if (startsRetentionGap && fill.timeMs < retentionStartMs) continue;
    const key = identityOf(fill);
    if (seen.has(key)) continue;
    seen.add(key);
    if (startsRetentionGap && fill.timeMs === retentionStartMs) cutoffFills.push(fill);
    else fresh.push(fill);
  }

  if (fresh.length === 0 && !startsRetentionGap) {
    // 빈 이력에서는 진행과 체결 경계를 유지하고 별도 충돌 검증에 쓸 최신 절단 관측만 기록한다.
    const result = emptyResult(prior, 'NO_NEW_FILLS');
    if (latestRetentionStartMs !== priorRetentionStartMs) {
      const boundary = prior?.statsBoundary ?? { time_ms: 0, keys: [], coverage: INCOMPLETE, epoch: 0 };
      result.progress.statsBoundary = { ...boundary, retention_start_ms: latestRetentionStartMs };
    }
    return result;
  }

  const counters = zeroCounters();
  const observed = fresh.length + cutoffFills.length;
  counters.observedAllDelta = observed;
  counters.observedDelta = observed;
  counters.supportedDelta = observed;

  let gapExcluded = priorGap?.excluded ?? null;
  if (startsRetentionGap) {
    const hadOpen = isOpen(state);
    // 앞선 부분 표본에서 이미 기록한 제외를 첫 관측 잔량으로 다시 세지 않는다.
    gapExcluded = gapExcluded === true || (hadOpen && state.quality === INCOMPLETE);
    if (!gapExcluded && ((hadOpen && state.quality === COMPLETE)
      || cutoffFills.some(fill => !isZero(fill.before) || !isZero(fill.after)))) {
      counters.excludedDelta += 1;
      gapExcluded = true;
    }
    closeFlat(state, INCOMPLETE);
  }

  fresh.sort((a, b) => a.timeMs - b.timeMs);
  const groups = [];
  for (const fill of fresh) {
    const last = groups[groups.length - 1];
    if (last !== undefined && last.timeMs === fill.timeMs) last.items.push(fill);
    else groups.push({ timeMs: fill.timeMs, items: [fill] });
  }

  const acc = { LONG: emptyAccumulator(), SHORT: emptyAccumulator() };
  const samples = [];
  let appliedTime = null;
  let appliedKeys = null;

  for (let index = 0; index < groups.length; index += 1) {
    const group = groups[index];
    // 절단 뒤 첫 묶음의 시작은 그 묶음에서 확인한다. 이후 시각과도 수량이 끊길 수 있다.
    const followsGap = index === 0 && gapExcluded !== null;
    const ordered = orderGroup(group.items, followsGap ? null : state.signedQty);
    // 사슬이 유일하게 정해지지 않으면 canonical을 전진시키지 않는다.
    if (ordered === null) return emptyResult(prior, 'CHAIN_UNCONFIRMED');
    if (cmp(ordered.startQty, state.signedQty) !== 0) {
      // 실제 이전 경계와 같은 시각이면 저장된 잔량에서 이어지는 순서를 증명해야 한다.
      if (group.timeMs === priorBoundary?.timeMs) return emptyResult(prior, 'CHAIN_UNCONFIRMED');
      adoptObserved(state, ordered.startQty, counters, !followsGap || !gapExcluded);
    }
    for (const fill of ordered.ordered) {
      if (cmp(fill.before, state.signedQty) !== 0) return emptyResult(prior, 'CHAIN_UNCONFIRMED');
      applyFill(state, fill, acc, samples, counters);
      if (appliedTime === null || fill.timeMs > appliedTime) {
        appliedTime = fill.timeMs;
        appliedKeys = new Set(fill.timeMs === priorBoundary?.timeMs ? priorBoundary.keys : []);
      }
      appliedKeys.add(fill.tid);
    }
  }

  const boundaryFirstValue = boundaryFirst(state);
  // 절단 뒤 체결이 없으면 최초 관측 수량을 아직 모른다. 같은 시각을 다시 처리하거나
  // 나중에 잔량을 처음 관측하면서 제외를 반복하지 않도록 그 사실을 경계에 보존한다.
  const statsBoundary = appliedTime === null
    ? {
      time_ms: retentionStartMs,
      keys: cutoffFills.map(fill => fill.tid).sort(),
      coverage: INCOMPLETE,
      epoch: priorBoundary?.epoch ?? 0,
      retention_start_ms: latestRetentionStartMs,
      retention_gap: { excluded: gapExcluded },
    }
    : {
      time_ms: appliedTime,
      keys: [...appliedKeys].sort(),
      coverage: COMPLETE,
      epoch: priorBoundary?.epoch ?? 0,
      // 다음 조회의 충돌 검증에서도 최신 절단 관측을 사용할 수 있도록 보존한다.
      ...(latestRetentionStartMs === null ? {} : { retention_start_ms: latestRetentionStartMs }),
      // 열린 완전 주기의 최초 체결 exact 식별만 남긴다. 시작이 미확인이면 키를 두지 않는다.
      ...(boundaryFirstValue === null ? {} : { first: boundaryFirstValue }),
    };

  const completedByDirection = { LONG: [], SHORT: [] };
  for (const direction of DIRECTIONS) {
    const item = buildCompletedItem(acc[direction]);
    if (item !== null) completedByDirection[direction].push(item);
  }

  const reason = counters.completeDelta > 0
    ? 'CYCLE_COMPLETED'
    : (counters.excludedDelta > 0 ? 'CYCLE_EXCLUDED' : 'HISTORY_APPLIED');

  return {
    progress: buildProgress(state, statsBoundary),
    completedByDirection,
    counters,
    completedSamples: samples,
    reason,
  };
}

export default { reduceHistorySamples };
