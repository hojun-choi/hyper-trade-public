// 조회 시도에서만 쓰는 페이지 증거다. 원문 대신 경계의 식별자와 reducer 입력만 보존한다.
import { isDeepStrictEqual } from 'node:util';

export function beginHistoryCollection(startMs) {
  return { cursor: startMs, lastMaxTime: -1, edge: new Set(), allKeys: new Map(), fills: new Map(),
    observedAllFills: 0, unsupportedFills: 0, duplicateFills: 0, uniqueAllFills: 0, uniqueSupportedFills: 0,
    windowEnded: false, provedEnded: false, retentionStartMs: null, retentionReason: null, uniqueTailFills: null };
}

function historyFillKey(row, time, startMs, endMs) {
  if (row?.time == null || !Number.isSafeInteger(time) || time < startMs || time > endMs
    || typeof row.coin !== 'string' || row.coin.length === 0 || row.tid == null || String(row.tid) === '') return null;
  return JSON.stringify([time, row.coin, String(row.tid)]);
}

// 이미 읽은 마지막 시각보다 1ms 앞에서 다시 시작한다. 겹침만으로 포화될 때만 폭을 줄인다.
export function historyPageStart(evidence) {
  return evidence.lastMaxTime < 0 || evidence.retryEdge ? evidence.cursor : Math.max(0, evidence.cursor - 1);
}

// 포화 페이지의 마지막 ms는 다음 포함 조회가 그 시각 전체를 열거할 때까지 미확정이다.
// 언제나 이전 경계의 모든 키를 대조하며, 다음 페이지가 같은 ms에 갇히면 전진하지 않는다.
export function acceptHistoryPage(evidence, page, { endMs, minPage, retainedCap, supports, normalize,
  requireFullWindow = false, requestStart = evidence.cursor }) {
  const overlap = requestStart < evidence.cursor;
  let maxTime = evidence.lastMaxTime;
  let unsupported = 0;
  let duplicates = 0;
  const fresh = new Map();
  const keys = new Set();
  const edge = new Set();
  const projectedRawFills = evidence.observedAllFills + page.length;
  if (requireFullWindow && projectedRawFills >= retainedCap) {
    return { error: 'RETAINED_FILL_CAP_REACHED', retentionReason: 'ARCHIVE_RAW_FILL_CAP_REACHED', projectedRawFills };
  }
  for (const row of page) {
    const time = Number(row?.time);
    const key = historyFillKey(row, time, requestStart, endMs);
    if (key === null) return { error: 'INVALID_FILL' };
    if (time < evidence.cursor && !evidence.allKeys.has(key)) return { error: 'PAGES_INCOMPLETE' };
    if (time <= evidence.cursor) keys.add(key);
    if (time > maxTime) {
      maxTime = time;
      edge.clear();
    }
    if (time === maxTime) edge.add(key);
    if (!supports(row.coin)) {
      unsupported += 1;
      if (!evidence.allKeys.has(key)) fresh.set(key, { time, fill: null });
      continue;
    }
    const fill = normalize(row);
    if (fill === null) return { error: 'INVALID_FILL' };
    const previous = evidence.fills.get(key) ?? fresh.get(key)?.fill;
    if (previous !== undefined) {
      if (!isDeepStrictEqual(previous, fill)) return { error: 'PAGES_INCOMPLETE' };
      duplicates += 1;
    } else fresh.set(key, { time, fill });
  }
  const terminal = page.length < minPage;
  if (overlap) {
    for (const [key, time] of evidence.allKeys) {
      if (time === requestStart && !keys.has(key)) return { error: 'PAGES_INCOMPLETE' };
    }
  }
  if (!terminal && maxTime <= evidence.cursor) {
    if (!overlap || !page.some(row => Number(row.time) < evidence.cursor)) return { error: 'PAGE_NO_PROGRESS' };
    // 여유 구간이 페이지를 채웠다. 새로 관측한 경계 키도 재요청에서 모두 확인한다.
    evidence.retryEdge = fresh;
    evidence.observedAllFills = projectedRawFills;
    evidence.unsupportedFills += unsupported;
    evidence.duplicateFills += duplicates;
    return { error: null, rawMaxTime: maxTime, normalized: 0, unsupported, duplicates,
      reason: 'PAGE_ADVANCED', retryEdge: true };
  }
  if (evidence.retryEdge) {
    for (const [key, value] of evidence.retryEdge) {
      if (!isDeepStrictEqual(fresh.get(key), value)) return { error: 'PAGES_INCOMPLETE' };
    }
  }
  for (const key of evidence.edge) if (!keys.has(key)) return { error: 'PAGES_INCOMPLETE' };

  delete evidence.retryEdge;
  // 새 키는 이전 페이지의 마지막 시각 이후이므로 이번 페이지 안에서만 정렬한다.
  let normalized = 0;
  const orderedFresh = [...fresh].sort(([, left], [, right]) => left.time - right.time);
  for (const [key, { time, fill }] of orderedFresh) {
    evidence.allKeys.set(key, time);
    if (fill !== null) {
      evidence.fills.set(key, fill);
      normalized += 1;
    }
  }
  // 일반 수집은 최근 1만 키를 유지한다. 절단 시각의 형제 체결은 reducer에서 완전 표본에 쓰지 않는다.
  for (const key of evidence.allKeys.keys()) {
    if (evidence.allKeys.size <= retainedCap) break;
    evidence.allKeys.delete(key);
    evidence.fills.delete(key);
  }
  evidence.observedAllFills = projectedRawFills;
  evidence.unsupportedFills += unsupported;
  evidence.duplicateFills += duplicates;
  evidence.uniqueAllFills += fresh.size;
  evidence.uniqueSupportedFills += normalized;
  evidence.windowEnded = terminal;
  const reachedCap = evidence.uniqueAllFills >= retainedCap;
  evidence.retentionReason = evidence.uniqueAllFills > retainedCap ? 'WINDOW_UNIQUE_FILL_CAP_EXCEEDED'
    : reachedCap ? 'WINDOW_UNIQUE_FILL_CAP_REACHED' : null;
  // 원문만 1만 행인 경우 창 뒤 체결이 앞의 체결을 밀어냈는지 대조해야 한다.
  evidence.provedEnded = terminal && (reachedCap || evidence.observedAllFills < retainedCap);
  evidence.retentionStartMs = terminal && reachedCap ? evidence.allKeys.values().next().value : null;
  if (!terminal) {
    evidence.cursor = maxTime;
    evidence.lastMaxTime = maxTime;
    evidence.edge = edge;
  }
  return { error: null, rawMaxTime: maxTime, normalized, unsupported, duplicates, retentionReason: evidence.retentionReason,
    reason: page.length === 0 ? 'PAGE_EMPTY' : terminal ? 'PAGE_SHORT' : 'PAGE_ADVANCED' };
}

// 고정창 밖의 체결은 계정 보존 한도 증거로만 센다. 표본과 원문 집계는 고정창 안에 둔다.
export function acceptHistoryTail(evidence, page, { startMs, minPage, retainedCap }) {
  if (!evidence.windowEnded || evidence.provedEnded || page.length >= minPage) return { error: 'PAGES_INCOMPLETE' };
  const keys = new Set();
  for (const row of page) {
    const key = historyFillKey(row, Number(row?.time), startMs, Infinity);
    if (key === null) return { error: 'INVALID_FILL' };
    keys.add(key);
  }
  const total = evidence.uniqueAllFills + keys.size;
  // 창 밖 응답은 절단 여부만 알려준다. 고정창 안 첫 시각 뒤의 검증된 체결은 그대로 보존한다.
  evidence.retentionStartMs = total >= retainedCap ? evidence.allKeys.values().next().value : null;
  evidence.retentionReason = total > retainedCap ? 'TAIL_UNIQUE_FILL_CAP_EXCEEDED'
    : total === retainedCap ? 'TAIL_UNIQUE_FILL_CAP_REACHED' : null;
  evidence.uniqueTailFills = keys.size;
  evidence.provedEnded = true;
  return { error: null, uniqueTailFills: keys.size, retentionReason: evidence.retentionReason,
    reason: page.length === 0 ? 'PAGE_EMPTY' : 'PAGE_SHORT' };
}
