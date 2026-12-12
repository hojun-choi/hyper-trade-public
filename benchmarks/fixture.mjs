import assert from 'node:assert/strict';

import { acceptHistoryPage, acceptHistoryTail, beginHistoryCollection, historyPageStart } from '../src/history/history-collection.mjs';
import { reduceHistorySamples } from '../src/history/history-samples.mjs';
import { acceptRecentHistoryPage, beginRecentHistory, recentHistoryRequest } from '../src/history/recent-history.mjs';

const retainedCap = 10_000;
const start = 1_700_000_000_000;
const options = { minPage: 500, maxPage: 2_000, retainedCap, supports: coin => coin === 'BTC', normalize };

function fill(time, tid, coin = 'BTC', opening = true) {
  return { time, tid: String(tid), coin, qty: '1', price: opening ? '100' : '110',
    side: opening ? 'BUY' : 'SELL', signedQtyBefore: opening ? '0' : '1' };
}

function normalize({ time, tid, coin, qty, price, side, signedQtyBefore }) {
  if (qty === null) return null;
  return { timeMs: time, tid, oid: tid, coin, qty, price, side, signedQtyBefore };
}

function data(count, { first = start, stride = 1, offset = 0 } = {}) {
  let supported = 0;
  return Array.from({ length: count }, (_, index) => {
    const time = first + index * stride;
    const tid = index + offset;
    if (index % 5 === 0) return fill(time, tid, 'ADA');
    return fill(time, tid, 'BTC', supported++ % 2 === 0);
  });
}

function rowsFrom(rows, startTime) {
  let left = 0;
  let right = rows.length;
  while (left < right) {
    const middle = Math.floor((left + right) / 2);
    if (rows[middle].time < startTime) left = middle + 1;
    else right = middle;
  }
  return left;
}

function historyPage(rows, { latest, startTime, endTime = Infinity }, limit, maxPage) {
  if (latest) return rows.slice(-maxPage).reverse();
  const index = rowsFrom(rows, startTime);
  return rows.slice(index, index + limit).filter(row => row.time <= endTime);
}

function collect(rows, config, { recent, limit = config.maxPage, initial = null } = {}) {
  const evidence = initial ?? (recent ? beginRecentHistory(beginHistoryCollection(0), config.endMs) : beginHistoryCollection(0));
  const requests = [];
  let maxPendingRows = 0;
  while (!evidence.provedEnded) {
    assert.ok(requests.length < 500, '시간 구간이 끝까지 진행해야 한다');
    const request = recent && !evidence.windowEnded ? recentHistoryRequest(evidence) : evidence.windowEnded
      ? { latest: false, startTime: config.endMs + 1, endTime: undefined }
      : { latest: false, startTime: evidence.cursor, endTime: config.endMs };
    const page = historyPage(rows, request, limit, config.maxPage);
    requests.push({ ...request, rows: page.length });
    const result = recent && !evidence.windowEnded ? acceptRecentHistoryPage(evidence, page, config) : evidence.windowEnded
      ? acceptHistoryTail(evidence, page, { ...config, startMs: request.startTime })
      : acceptHistoryPage(evidence, page, config);
    assert.equal(result.error, null);
    if (recent) {
      const { window, pending } = evidence.recent;
      const pendingRows = pending.reduce((sum, item) => sum + item.collection.allKeys.size,
        window?.collection.allKeys.size ?? 0);
      maxPendingRows = Math.max(maxPendingRows, pendingRows);
    }
    assert.ok(evidence.allKeys.size <= config.retainedCap);
  }
  return { evidence, requests, maxPendingRows };
}

function reduce(evidence) {
  return reduceHistorySamples({ fills: [...evidence.fills.values()], covered: {
    complete: evidence.provedEnded, provedEnded: evidence.provedEnded, retentionStartMs: evidence.retentionStartMs,
  } });
}

export { retainedCap, start, options, fill, normalize, data, historyPage, collect, reduce };
