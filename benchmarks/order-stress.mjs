// 경로 생성과 정답 비교는 측정 구간 밖에 둔다. GC와 프로세스 스케줄링은 포함된다.
import assert from 'node:assert/strict';
import { performance } from 'node:perf_hooks';
import { orderGroup } from '../src/history/history-order.mjs';
import { scenario, shuffle } from './order-scenarios.mjs';

const warmups = 8;
const samples = 51;
const results = [];
const round = ms => Number(ms.toFixed(4));
for (const size of [100, 1000, 5000, 10000]) {
  const cases = [['linear'], ['unique'], ['ambiguous'], ['disconnected']];
  if (size === 10000) for (const n of [1, 10, 100, 1000]) cases.push(['unique', n]);
  for (const [kind, count] of cases) {
    const { edges, unique, branchPoints, maxChoices } = scenario(kind, size, count);
    if (count !== undefined) assert.equal(branchPoints, count);
    const timings = [];
    for (let i = 1; i <= warmups + samples; i++) {
      const input = shuffle(edges, i);
      const t = performance.now();
      const result = orderGroup(input, '0');
      const elapsed = performance.now() - t;
      if (unique) {
        assert.equal(result.startQty, '0');
        assert.equal(result.ordered.length, edges.length);
        for (let j = 0; j < edges.length; j++) assert.equal(result.ordered[j], edges[j]);
      } else {
        assert.equal(result, null);
      }
      if (i > warmups) timings.push(elapsed);
    }
    timings.sort((a, b) => a - b);
    const percentile = q => round(timings[Math.ceil(q * timings.length) - 1]);
    results.push({ size, kind, branchPoints, maxChoices, expected: unique ? 'ordered' : 'hold',
      passed: timings.length, p50Ms: percentile(0.5), p95Ms: percentile(0.95) });
  }
}
console.log(JSON.stringify({ node: process.version, platform: process.platform, arch: process.arch,
  warmups, samples, results }, null, 2));
