// 정규화가 끝난 동일 시각 체결의 순서 결정 비용만 측정한다.
import { orderGroup, graphOrder } from '../src/history/history-order.mjs';
import { performance } from 'node:perf_hooks';

let sink = 0;
function measure(fn, fills, n) {
  const start = performance.now();
  for (let i = 0; i < n; i++) sink += fn(fills, '0').ordered.length;
  return (performance.now() - start) * 1e6 / n;
}
for (const size of [1, 2, 3, 4, 8, 16, 32, 64, '분기']) {
  const fills = size === '분기'
    ? [{ before: '0', after: '2' }, { before: '1', after: '0' }, { before: '0', after: '1' }]
    : Array.from({ length: size }, (_, i) => ({ before: String(i), after: String(i + 1) })).reverse();
  const n = Math.ceil(60000 / fills.length);
  const methods = [orderGroup, graphOrder];
  const results = [[], []];
  for (let i = 0; i < 12; i++) {
    for (const j of [i % 2, 1 - i % 2]) {
      const cost = measure(methods[j], fills, n);
      if (i >= 3) results[j].push(cost);
    }
  }
  const [hybrid, graph] = results.map(a => Math.round(a.sort((a,b) => a - b)[4]));
  console.log({ size, hybrid, graph });
}
if (!sink) throw new Error('측정 실패');
