import assert from 'node:assert/strict';
import test from 'node:test';

import { acceptHistoryPage, acceptHistoryTail, beginHistoryCollection, historyPageStart } from '../src/history/history-collection.mjs';
import { acceptRecentHistoryPage, beginRecentHistory, recentHistoryRequest } from '../src/history/recent-history.mjs';

import { retainedCap, start, options, fill, normalize, data, historyPage, collect, reduce } from '../benchmarks/fixture.mjs';

test('20만 건 중 미지원 체결을 포함한 최신 1만 건과 통계가 기존 전방 순회와 일치한다', () => {
  const rows = data(200_000);
  const config = { ...options, endMs: rows.at(-1).time };
  for (const limit of [500, 2_000]) {
    const baseline = collect(rows, config, { limit });
    const current = collect(rows, config, { limit, recent: true });
    assert.equal(current.evidence.retentionStartMs, rows.at(-retainedCap).time);
    assert.deepEqual(current.evidence.allKeys, baseline.evidence.allKeys);
    assert.deepEqual(current.evidence.fills, baseline.evidence.fills);
    assert.equal(current.evidence.fills.size, 8_000);
    assert.deepEqual(reduce(current.evidence), reduce(baseline.evidence));
    assert.ok(current.requests.length < baseline.requests.length / 4);
    assert.ok(current.evidence.observedAllFills < retainedCap * 1.2);
  }
});

test('균일한 2만 4천 건에서 기존 전방 수집보다 적게 조회하고 마지막 40건의 폭을 좁힌다', () => {
  const rows = data(24_000);
  const config = { ...options, endMs: rows.at(-1).time };
  const previous = collect(rows, config);
  const current = collect(rows, config, { recent: true });
  assert.equal(previous.requests.length, 13);
  assert.equal(current.requests.length, 7);
  assert.deepEqual(current.evidence.allKeys, previous.evidence.allKeys);
  const last = current.requests.at(-1);
  assert.equal(last.rows, 42);
  assert.equal(last.endTime - last.startTime + 1, 42);
});

test('빈 최신 응답과 2천 미만 응답은 단건으로 완료하고 고정 종료 이후 체결을 집계에서 제외한다', () => {
  for (const count of [0, 1, 500, 1_999]) {
    const rows = data(count);
    const endMs = count === 0 ? start : rows.at(-1).time - 1;
    const { evidence, requests } = collect(rows, { ...options, endMs }, { recent: true });
    assert.deepEqual(requests, [{ latest: true, startTime: 0, endTime: undefined, rows: count }]);
    assert.equal(evidence.observedAllFills, Math.max(0, count - 1));
    assert.equal(evidence.uniqueAllFills, Math.max(0, count - 1));
    assert.equal(evidence.retentionStartMs, null);
    assert.ok([...evidence.fills.values()].every(row => row.timeMs <= endMs));
  }
});

test('2천 건으로 포화된 뒤 희소한 과거 이력은 시각 0을 확인하고 끝낸다', () => {
  const rows = data(2_002);
  const endMs = rows.at(-1).time;
  const { evidence, requests } = collect(rows, { ...options, endMs }, { recent: true });
  assert.equal(requests.length, 4);
  assert.equal(requests[1].startTime, rows[2].time);
  assert.equal(requests[1].endTime, rows[2].time + 1);
  assert.equal(requests[2].endTime, rows[2].time + 1);
  assert.equal(requests[2].rows, 4);
  assert.equal(requests[3].startTime, 0);
  assert.equal(evidence.uniqueAllFills, 2_002);
  assert.equal(evidence.retentionStartMs, null);
});

test('고유 1만 건 미만은 시각 0까지 확인하고 정확히 1만 건을 확보하면 보존 절단을 기록한다', () => {
  for (const count of [9_999, 10_000, 10_001]) {
    const rows = data(count);
    const config = { ...options, endMs: rows.at(-1).time };
    const current = collect(rows, config, { recent: true });
    assert.deepEqual(current.evidence.allKeys, collect(rows, config).evidence.allKeys);
    if (count < retainedCap) {
      assert.equal(current.requests.at(-2).startTime, 0);
      assert.equal(current.requests.at(-1).startTime, config.endMs + 1);
      assert.equal(current.evidence.retentionStartMs, null);
      assert.equal(current.evidence.retentionReason, null);
    } else {
      assert.equal(current.evidence.retentionStartMs, rows.at(-retainedCap).time);
      assert.equal(current.evidence.retentionReason, 'WINDOW_UNIQUE_FILL_CAP_REACHED');
    }
  }
});

test('같은 밀리초와 tid의 다른 코인은 최신 최저 시각과 보존 절단점에서 구분한다', () => {
  const edgeRows = data(2_001);
  edgeRows[0] = { ...edgeRows[1], coin: 'ADA' };
  const edge = collect(edgeRows, { ...options, endMs: edgeRows.at(-1).time }, { recent: true });
  assert.equal(edge.requests[1].rows, 3);
  assert.equal(edge.evidence.uniqueAllFills, edgeRows.length);
  assert.equal(edge.evidence.duplicateFills, 6);
  assert.equal(edge.evidence.allKeys.get(JSON.stringify([edgeRows[0].time, 'ADA', edgeRows[0].tid])), edgeRows[0].time);

  const cutRows = data(12_000);
  cutRows[1_999] = { ...cutRows[1_999], time: cutRows[2_000].time };
  const config = { ...options, endMs: cutRows.at(-1).time };
  const current = collect(cutRows, config, { recent: true }).evidence;
  const previous = collect(cutRows, config).evidence;
  assert.equal(current.retentionStartMs, cutRows[2_000].time);
  assert.equal(current.retentionReason, 'WINDOW_UNIQUE_FILL_CAP_EXCEEDED');
  assert.deepEqual(current.allKeys, previous.allKeys);
  assert.deepEqual(reduce(current), reduce(previous));
});

test('밀도가 급증한 과거 창에서 최신 부분부터 검증하고 읽은 오래된 구간을 제한한다', () => {
  const dense = data(180_000);
  const sparse = data(2_000, { first: dense.at(-1).time + 1, stride: 10_000, offset: dense.length });
  const rows = [...dense, ...sparse];
  const config = { ...options, endMs: rows.at(-1).time };
  const current = collect(rows, config, { recent: true, limit: 500 });
  const baseline = collect(rows, config, { limit: 500 });
  assert.deepEqual(current.evidence.allKeys, baseline.evidence.allKeys);
  assert.ok(current.requests.length < 100);
  assert.ok(current.maxPendingRows < retainedCap + 4_000);
  assert.ok(current.evidence.observedAllFills < 35_000);
});

test('최신 경계의 누락·값 변동·같은 밀리초 포화·잘못된 행은 완료 근거를 만들지 않는다', () => {
  const rows = data(2_002);
  const config = { ...options, endMs: rows.at(-1).time };
  const evidence = beginRecentHistory(beginHistoryCollection(0), config.endMs);
  const latest = historyPage(rows, recentHistoryRequest(evidence), config.maxPage, config.maxPage);
  assert.equal(acceptRecentHistoryPage(evidence, latest, config).error, null);
  const boundary = latest.at(-1);
  const before = structuredClone(evidence);
  for (const [error, page] of [
    ['PAGES_INCOMPLETE', [fill(boundary.time, 'changed-tid'), latest.at(-2)]],
    ['PAGES_INCOMPLETE', [{ ...boundary, qty: '2' }, latest.at(-2)]],
    ['PAGE_NO_PROGRESS', [boundary, ...Array.from({ length: 499 }, (_, index) => fill(boundary.time, `tie-${index}`))]],
    ['INVALID_FILL', [{ ...boundary, qty: null }, latest.at(-2)]],
  ]) {
    assert.equal(acceptRecentHistoryPage(evidence, page, config).error, error);
    assert.deepEqual(evidence, before);
    assert.equal(evidence.provedEnded, false);
  }
});

test('부분 창을 재개할 때 마지막 밀리초를 포함하고 그 경계가 빠지면 전체 완료를 보류한다', () => {
  const rows = data(24_000);
  const config = { ...options, endMs: rows.at(-1).time };
  const evidence = beginRecentHistory(beginHistoryCollection(0), config.endMs);
  for (let index = 0; index < 3; index += 1) {
    const page = historyPage(rows, recentHistoryRequest(evidence), 500, config.maxPage);
    assert.equal(acceptRecentHistoryPage(evidence, page, config).error, null);
  }
  const resume = structuredClone(evidence);
  const next = recentHistoryRequest(resume);
  assert.deepEqual(next, recentHistoryRequest(evidence));
  const page = historyPage(rows, next, 500, config.maxPage);
  assert.equal(page[0].time, next.startTime);
  assert.equal(next.startTime, resume.recent.window.collection.lastMaxTime - 1);
  assert.equal(acceptRecentHistoryPage(resume, page.slice(1), config).error, 'PAGES_INCOMPLETE');
  assert.deepEqual(resume, evidence);
  const completed = collect(rows, config, { limit: 500, recent: true, initial: resume });
  assert.deepEqual(completed.requests[0], { ...next, rows: 500 });
  assert.deepEqual(completed.evidence.allKeys, collect(rows, config, { limit: 500 }).evidence.allKeys);
});

test('창 밖 체결만으로 최신 응답이 포화되면 보류하고 짧은 응답은 빈 창으로 완료한다', () => {
  const config = { ...options, endMs: start };
  const future = data(2_000, { first: start + 1 });
  const evidence = beginRecentHistory(beginHistoryCollection(0), start);
  const before = structuredClone(evidence);
  assert.equal(acceptRecentHistoryPage(evidence, future, config).error, 'PAGES_INCOMPLETE');
  assert.deepEqual(evidence, before);
  assert.equal(acceptRecentHistoryPage(evidence, future.slice(1), config).error, null);
  assert.equal(evidence.provedEnded, true);
  assert.equal(evidence.fills.size, 0);
  assert.equal(evidence.observedAllFills, 0);
  assert.equal(evidence.uniqueTailFills, null);
});

test('최저 시각 500건은 다음 체결을 확인해야 통과하며 시각 간격이 길어도 같은 표본을 얻는다', () => {
  for (const gap of [1, 100]) {
    const rows = [fill(start - 1, 'old'), ...data(500).map(row => ({ ...row, time: start })),
      ...data(1500, { first: start + gap, offset: 500 })];
    const config = { ...options, endMs: rows.at(-1).time };
    const { requests, evidence } = collect(rows, config, { recent: true });
    assert.equal(requests[1].endTime, start + 1);
    if (gap > 1) assert.equal(requests[2].endTime, start + gap);
    const previous = collect(rows, config).evidence;
    assert.deepEqual(evidence.allKeys, previous.allKeys);
    assert.deepEqual(evidence.fills, previous.fills);
    const limited = beginRecentHistory(beginHistoryCollection(0), config.endMs);
    let result;
    for (let i = 0; i < (gap > 1 ? 3 : 2); i += 1) {
      const page = historyPage(rows, recentHistoryRequest(limited), 500, config.maxPage);
      result = acceptRecentHistoryPage(limited, page, config);
    }
    assert.equal(result.error, 'PAGE_NO_PROGRESS');
    assert.equal(limited.provedEnded, false);
  }
});

test('1ms 여유만으로 전방 페이지가 포화되면 경계 키를 보존한 채 같은 시각부터 다시 시도한다', () => {
  const prior = data(499).map(row => ({ ...row, time: start }));
  const edge = fill(start + 1, 'edge');
  const evidence = beginHistoryCollection(0);
  const accept = page => acceptHistoryPage(evidence, page, { ...options, endMs: start + 10,
    requestStart: historyPageStart(evidence) });
  assert.equal(accept([...prior, edge]).error, null);
  assert.equal(historyPageStart(evidence), start);
  assert.equal(accept([...prior, edge]).retryEdge, true);
  assert.equal(historyPageStart(evidence), start + 1);
  assert.equal(accept([fill(start + 2, 'next')]).error, 'PAGES_INCOMPLETE');
  assert.equal(accept([edge, fill(start + 2, 'next')]).error, null);
  assert.equal(evidence.uniqueAllFills, 501);
  assert.equal(evidence.provedEnded, true);
});

test('과거 조회가 500행 이상이어도 반환한 마지막 시각 앞의 기존 키가 빠지면 보류한다', () => {
  const rows = data(4_000);
  const config = { ...options, endMs: rows.at(-1).time };
  const evidence = beginRecentHistory(beginHistoryCollection(0), config.endMs);
  for (let i = 0; i < 2; i += 1) {
    const page = historyPage(rows, recentHistoryRequest(evidence), 2000, 2000);
    assert.equal(acceptRecentHistoryPage(evidence, page, config).error, null);
  }
  const before = structuredClone(evidence);
  for (const count of [499, 1_989]) {
    const missing = [...rows.slice(2000 - count, 2000), rows[2001]];
    assert.equal(acceptRecentHistoryPage(evidence, missing, config).error, 'PAGES_INCOMPLETE');
    assert.deepEqual(evidence, before);
  }
  const full = historyPage(rows, recentHistoryRequest(evidence), 2000, 2000);
  assert.equal(acceptRecentHistoryPage(evidence, full, config).error, null);
  assert.equal(evidence.uniqueAllFills, 3990);
});

test('고정창 안 원문이 한도에 미달하면 이후 체결로 첫 완료 표본을 절단하지 않는다', () => {
  const rows = data(10_000);
  rows[0] = fill(start, 'open');
  rows[1] = fill(start + 1, 'close', 'BTC', false);
  for (const count of [8_001, 9_000, 9_999]) {
    const config = { ...options, endMs: rows[count - 1].time };
    const prior = collect(rows, config).evidence;
    const { evidence, requests } = collect(rows, config, { recent: true });
    assert.equal(evidence.uniqueAllFills, count);
    assert.equal(evidence.observedAllFills >= retainedCap, count === 9_999);
    assert.equal(requests.filter(row => !row.latest && row.endTime === undefined).length, count === 9_999 ? 1 : 0);
    assert.equal(evidence.retentionStartMs, count === 9_999 ? start : null);
    assert.equal(evidence.retentionStartMs, prior.retentionStartMs);
    assert.equal(evidence.uniqueTailFills, prior.uniqueTailFills);
    assert.deepEqual(reduce(evidence), reduce(prior));
  }
});

test('과거 구간 앞의 공백과 빈 구간을 지나도 실제 최저 체결 시각보다 1ms 뒤까지 확인한다', () => {
  const rows = data(24_000, { stride: 1_000 });
  const config = { ...options, endMs: rows.at(-1).time };
  const evidence = beginRecentHistory(beginHistoryCollection(0), config.endMs);
  for (let i = 0; i < 3; i += 1) {
    const page = historyPage(rows, recentHistoryRequest(evidence), 2000, 2000);
    assert.equal(acceptRecentHistoryPage(evidence, page, config).error, null);
  }
  const before = structuredClone(evidence);
  const next = recentHistoryRequest(evidence);
  assert.equal(next.endTime, rows[20_011].time + 1);
  assert.equal(next.endTime - evidence.recent.window.end, 7);
  const page = historyPage(rows, next, 2000, 2000);
  assert.equal(page.at(-1).time, rows[20_011].time);
  assert.equal(acceptRecentHistoryPage(evidence, [{ ...page.at(-1), tid: 'changed' }], config).error, 'PAGES_INCOMPLETE');
  assert.deepEqual(evidence, before);
  const current = collect(rows, config, { recent: true, initial: evidence });
  assert.deepEqual(current.requests[0], { ...next, rows: page.length });
  assert.deepEqual(current.evidence.allKeys, collect(rows, config).evidence.allKeys);
  const sparse = rows.slice(-2_000);
  const { requests } = collect(sparse, config, { recent: true });
  assert.equal(requests.at(-1).startTime, 0);
  assert.equal(requests.at(-1).endTime, sparse[0].time + 1);
  assert.equal(requests.at(-1).rows, 1);
});
