import { pathToFileURL } from 'node:url';
// 외부 요청 없이 같은 시간순 원본을 두 수집기에 공급한다.
import assert from 'node:assert/strict';
import { collect, data, fill, options, reduce, start } from './fixture.mjs';

export function sample24k() {
  const rows = Array.from({ length: 24000 }, (_, i) => fill(start + i * 1000, i, 'DOGE'));
  for (const i of [0, 1, 13999, 14000, 14001, 14002, 23999]) {
    rows[i] = fill(rows[i].time, i, 'BTC', [1, 14000, 14002].includes(i));
  }
  rows[13999].time = rows[14000].time;
  rows[23999].qty = '2';
  return rows;
}

function measure(rows, recent) {
  const { requests, evidence } = collect(rows, { ...options, endMs: rows.at(-1).time + 25000 }, { recent });
  const sizes = requests.map(r => r.rows);
  return { evidence, metrics: {
    requests: sizes.length,
    rows: sizes.reduce((a, b) => a + b, 0),
    weight: sizes.reduce((n, size) => n + 20 + Math.ceil(size / 20), 0),
    retained: evidence.allKeys.size,
  } };
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const results = [];
  for (const rows of [sample24k(), data(200_000)]) {
    const before = measure(rows, false);
    const after = measure(rows, true);
    // 절단 시각 자체는 표본에서 제외하므로 그 시각의 일부 키가 달라도 된다.
    assert.equal(after.evidence.retentionStartMs, before.evidence.retentionStartMs);
    assert.equal(after.metrics.retained, 10_000);
    assert.deepEqual(reduce(after.evidence), reduce(before.evidence));
    assert.ok(after.metrics.weight < before.metrics.weight);
    results.push({ input: rows.length, before: before.metrics, after: after.metrics, sameStats: true });
  }
  console.log(JSON.stringify(results, null, 2));
}
