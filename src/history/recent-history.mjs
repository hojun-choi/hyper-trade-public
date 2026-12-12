import { isDeepStrictEqual } from 'node:util';
import { acceptHistoryPage, beginHistoryCollection, historyPageStart } from './history-collection.mjs';

const MAX_FORWARD_PAGES = 2;
const DEFAULT_MAX_PAGE = 2_000;

export function beginRecentHistory(evidence, endMs) {
  evidence.recent = { endMs, phase: 'latest', window: null, pending: [], seed: null,
    retainedOldestMs: null, targetRows: null };
  return evidence;
}

export function recentHistoryRequest(evidence) {
  const { phase, window } = evidence.recent;
  if (phase === 'latest') return { latest: true, startTime: 0, endTime: undefined };
  // 과거 구간의 끝은 이미 확인한 최저 시각보다 1ms 뒤까지 겹친다.
  // 조회 범위의 앞부분에 거래가 없더라도 실제로 보존한 체결을 다시 확인한다.
  const oldest = phase === 'seedEdge' ? window.end : evidence.recent.retainedOldestMs;
  const overlapEnd = oldest + 1;
  return { latest: false, startTime: historyPageStart(window.collection),
    endTime: window.probe?.end ?? Math.min(overlapEnd, evidence.recent.endMs) };
}

function timeWindow(start, end) {
  return { start, end, pages: 0, collection: beginHistoryCollection(start) };
}

function queryWindow(evidence, window, phase = 'past') {
  evidence.recent.phase = phase;
  evidence.recent.window = window;
  evidence.cursor = window.collection.cursor;
}

function pastWindow(end, width) {
  return timeWindow(Math.max(0, end - width + 1), end);
}

function targetRows(evidence, retainedCap) {
  return Math.min(retainedCap - evidence.uniqueAllFills, evidence.recent.targetRows);
}

function recordPage(evidence, pageLength, result) {
  evidence.observedAllFills += pageLength;
  evidence.unsupportedFills += result.unsupported;
  evidence.duplicateFills += result.duplicates;
  evidence.lastMaxTime = result.rawMaxTime;
}

// 검증된 구간은 최신순으로 확장하므로 이미 보존한 신규 키를 다시 정렬하지 않는다.
function retainWindow(evidence, collection, retainedCap) {
  evidence.uniqueAllFills += collection.uniqueAllFills;
  evidence.uniqueSupportedFills += collection.uniqueSupportedFills;
  const descending = [...collection.allKeys].sort(([, left], [, right]) => left - right).reverse();
  for (const [key, time] of descending) {
    if (evidence.allKeys.size >= retainedCap) break;
    evidence.allKeys.set(key, time);
    if (collection.fills.has(key)) evidence.fills.set(key, collection.fills.get(key));
    evidence.recent.retainedOldestMs = time;
  }
}

function finishPast(evidence, retainedCap) {
  const reached = evidence.uniqueAllFills >= retainedCap;
  if (reached) {
    evidence.retentionReason = evidence.uniqueAllFills > retainedCap
      ? 'WINDOW_UNIQUE_FILL_CAP_EXCEEDED' : 'WINDOW_UNIQUE_FILL_CAP_REACHED';
    evidence.retentionStartMs = evidence.recent.retainedOldestMs;
  }
  // 최신 응답에 섞인 창 밖 행은 절단 근거로 쓰지 않는다.
  // 원문만 한도에 닿으면 기존 수집과 똑같이 창 뒤의 짧은 응답을 따로 대조한다.
  evidence.windowEnded = true;
  evidence.provedEnded = reached || evidence.observedAllFills < retainedCap;
  evidence.allKeys = new Map([...evidence.allKeys].reverse());
  evidence.fills = new Map([...evidence.fills].reverse());
  const recent = evidence.recent;
  recent.window = null;
  recent.pending = [];
  recent.seed = null;
  if (!evidence.provedEnded) evidence.cursor = recent.endMs + 1;
}

function acceptLatestHistoryPage(evidence, page, options) {
  const { retainedCap, maxPage = DEFAULT_MAX_PAGE } = options;
  const { endMs } = evidence.recent;
  const recent = evidence.recent;
  const fixed = [];
  const future = [];
  for (const row of page) {
    if (Number(row?.time) > endMs) future.push(row);
    else fixed.push(row);
  }
  const seed = beginHistoryCollection(0);
  const result = acceptHistoryPage(seed, fixed, { ...options, minPage: Infinity, retainedCap: Infinity });
  if (result.error) return result;
  const tail = beginHistoryCollection(endMs + 1);
  const futureResult = acceptHistoryPage(tail, future, { ...options, endMs: Infinity, minPage: Infinity,
    retainedCap: Infinity, supports: () => false });
  if (futureResult.error) return futureResult;
  // 창 밖 체결만으로 최신 응답이 포화되면 과거 보존 범위를 확정할 수 없다.
  if (future.length >= maxPage) return { error: 'PAGES_INCOMPLETE' };
  const short = page.length < maxPage;
  recent.targetRows = Math.max(1, maxPage - Math.ceil(maxPage / 200));
  recordPage(evidence, fixed.length, result);
  if (short) {
    retainWindow(evidence, seed, retainedCap);
    finishPast(evidence, retainedCap);
  } else {
    // 최신 응답은 가장 오래된 ms의 일부만 담을 수 있다. 확인한 모든 키의 재등장을 요구한다.
    const oldest = seed.allKeys.values().next().value;
    const window = timeWindow(oldest, oldest);
    for (const [key, time] of seed.allKeys) {
      if (time !== oldest) break;
      window.collection.edge.add(key);
      window.collection.allKeys.set(key, time);
      if (seed.fills.has(key)) window.collection.fills.set(key, seed.fills.get(key));
    }
    recent.seed = { collection: seed, span: result.rawMaxTime - oldest + 1 };
    queryWindow(evidence, window, 'seedEdge');
  }
  return { ...result, reason: evidence.provedEnded ? result.reason : 'PAGE_ADVANCED',
    retentionReason: evidence.retentionReason };
}

function acceptSeedEdge(evidence, page, options) {
  const { retainedCap } = options;
  const { seed, window } = evidence.recent;
  const result = acceptHistoryPage(window.collection, page, { ...options, endMs: window.end, retainedCap: Infinity });
  if (result.error) return result;
  recordPage(evidence, options.rawLength, result);
  for (const [key, time] of window.collection.allKeys) seed.collection.allKeys.set(key, time);
  for (const [key, fill] of window.collection.fills) seed.collection.fills.set(key, fill);
  seed.collection.uniqueAllFills += window.collection.uniqueAllFills;
  seed.collection.uniqueSupportedFills += window.collection.uniqueSupportedFills;
  retainWindow(evidence, seed.collection, retainedCap);
  evidence.recent.seed = null;
  if (window.start === 0 || evidence.uniqueAllFills >= retainedCap) finishPast(evidence, retainedCap);
  else {
    const width = Math.max(1, Math.floor(seed.span / seed.collection.uniqueAllFills * targetRows(evidence, retainedCap)));
    queryWindow(evidence, pastWindow(window.start - 1, width));
  }
  return { ...result, retentionReason: evidence.retentionReason };
}

function splitDenseWindow(evidence, window, retainedCap) {
  const { collection, start, end } = window;
  const next = Math.max(collection.cursor + 1, start + Math.ceil((end - start) / 2));
  const { pending } = evidence.recent;
  // 먼저 상단을 읽고, 필요할 때만 기존 접두 구간의 마지막 ms와 비어 있는 중간 구간을 확인한다.
  pending.push({ ...window, end: collection.cursor });
  if (next > collection.cursor + 1) pending.push(timeWindow(collection.cursor + 1, next - 1));
  queryWindow(evidence, timeWindow(next, end));

  // 서로 겹치지 않는 최신 구간의 관측 키가 이미 충분하면 그보다 오래된 대기 구간은 폐기한다.
  let observed = evidence.uniqueAllFills;
  for (let index = pending.length - 1; index > 0; index -= 1) {
    observed += pending[index].collection.uniqueAllFills;
    if (observed >= retainedCap) {
      pending.splice(0, index);
      break;
    }
  }
}

function acceptPastHistoryPage(evidence, page, options) {
  const { window, pending } = evidence.recent;
  const { retainedCap, threshold } = options;
  const { collection } = window;
  const result = acceptHistoryPage(collection, page, { ...options, endMs: window.end, retainedCap: Infinity });
  if (result.error) return result;
  recordPage(evidence, options.rawLength, result);
  if (result.retryEdge) return result;
  window.pages += 1;
  if (collection.windowEnded) {
    retainWindow(evidence, collection, retainedCap);
    if (evidence.uniqueAllFills >= retainedCap || window.start === 0) finishPast(evidence, retainedCap);
    else if (pending.length > 0) queryWindow(evidence, pending.pop());
    else {
      const span = window.end - window.start + 1;
      const count = collection.uniqueAllFills;
      // 희소한 창에서는 앞쪽 전체를 조회하고 실제로 밀집한 응답만 좁혀 읽는다.
      const width = count < threshold / 4 ? Infinity
        : Math.max(1, Math.min(span * 2, Math.floor(span / count * targetRows(evidence, retainedCap))));
      queryWindow(evidence, pastWindow(window.start - 1, width));
    }
  } else if (window.pages >= MAX_FORWARD_PAGES && collection.cursor < window.end) {
    evidence.recent.targetRows = Math.min(evidence.recent.targetRows, page.length - 1);
    splitDenseWindow(evidence, window, retainedCap);
  } else evidence.cursor = collection.cursor;
  return { ...result, retentionReason: evidence.retentionReason };
}

export function acceptRecentHistoryPage(evidence, page, options) {
  const phase = evidence.recent.phase;
  if (phase === 'latest') return acceptLatestHistoryPage(evidence, page, options);
  const { window, seed } = evidence.recent;
  const { startTime, endTime } = recentHistoryRequest(evidence);
  const known = seed?.collection ?? evidence;
  const inside = [], newer = [];
  for (const row of page) (Number(row?.time) > window.end ? newer : inside).push(row);
  const checked = beginHistoryCollection(window.end + 1);
  const overlap = acceptHistoryPage(checked, newer, { ...options, requestStart: window.end + 1,
    endMs: endTime, minPage: Infinity, retainedCap: Infinity });
  if (overlap.error) return overlap;
  for (const key of checked.allKeys.keys()) {
    if (!known.allKeys.has(key) || !isDeepStrictEqual(checked.fills.get(key), known.fills.get(key))) {
      return { error: 'PAGES_INCOMPLETE' };
    }
  }
  // 포화 응답도 반환된 마지막 시각보다 앞선 밀리초의 키는 모두 있어야 한다.
  const verifiedEnd = page.length < options.minPage ? endTime : overlap.rawMaxTime - 1;
  for (const [key, time] of known.allKeys) {
    if (time > window.end && time <= verifiedEnd && !checked.allKeys.has(key)) return { error: 'PAGES_INCOMPLETE' };
  }
  if (window.probe) {
    if (!newer.length) return { error: 'PAGE_NO_PROGRESS' };
    const replay = beginHistoryCollection(startTime);
    const verified = acceptHistoryPage(replay, inside, { ...options, requestStart: startTime,
      endMs: window.end, minPage: Infinity, retainedCap: Infinity });
    if (verified.error) return verified;
    for (const key of window.probe.seen.allKeys.keys()) {
      if (!replay.allKeys.has(key) || !isDeepStrictEqual(replay.fills.get(key), window.probe.seen.fills.get(key))) {
        return { error: 'PAGES_INCOMPLETE' };
      }
    }
  }
  // 다음 시각의 기존 키를 실제로 읽으면 이 구간 마지막 밀리초까지 열거됐다는 근거가 된다.
  const accept = phase === 'seedEdge' ? acceptSeedEdge : acceptPastHistoryPage;
  const result = accept(evidence, inside, { ...options, requestStart: startTime,
    minPage: newer.length ? Infinity : options.minPage, threshold: options.minPage, rawLength: page.length });
  if (result.error === 'PAGE_NO_PROGRESS' && !window.probe && page.length < (options.maxPage ?? DEFAULT_MAX_PAGE)) {
    let next = Infinity;
    for (const time of known.allKeys.values()) if (time > window.end && time < next) next = time;
    if (next === Infinity || next <= endTime) return result;
    // 바로 다음 1ms에 체결이 없다면 이미 확인한 다음 체결까지 한 번만 더 넓힌다.
    const seen = beginHistoryCollection(startTime);
    const held = acceptHistoryPage(seen, inside, { ...options, requestStart: startTime,
      endMs: window.end, minPage: Infinity, retainedCap: Infinity });
    if (held.error) return held;
    window.probe = { end: next, seen };
    recordPage(evidence, page.length, held);
    return { ...held, reason: 'PAGE_ADVANCED' };
  }
  if (!result.error) {
    evidence.duplicateFills += newer.length - overlap.unsupported;
    evidence.unsupportedFills += overlap.unsupported;
  }
  return result;
}
