import assert from 'node:assert/strict';
import test from 'node:test';
import { scenario, shuffle, normalize } from '../benchmarks/order-scenarios.mjs';
import { reduceHistorySamples } from '../src/history/history-samples.mjs';
import { orderGroup } from '../src/history/history-order.mjs';

const covered = { complete: true, provedEnded: true };

test('단일 밀리초의 3,333개 분기점을 통과한 체결 1만 건은 한 번만 집계한다', () => {
  const { edges, branchPoints } = scenario('unique', 10000);
  assert.equal(branchPoints, 3333);
  const fills = shuffle(edges, 7).map(normalize);
  const result = reduceHistorySamples({ fills, covered });
  assert.equal(result.completedSamples.length, 1);
  assert.equal(result.completedSamples[0].firstFill.tid, '1');
  assert.equal(result.progress.statsInitialOid, '3');
  assert.equal(result.progress.statsSignedQty, '3334');
  assert.equal(result.progress.statsBoundary.keys.length, 10000);
  const replay = reduceHistorySamples({ fills: fills.reverse(), prior: result.progress, covered });
  assert.equal(replay.completedSamples.length, 0);
  assert.deepEqual(replay.progress, result.progress);
});

for (const kind of ['ambiguous', 'disconnected']) {
  test('체결 1만 건의 순서를 증명할 수 없으면 기존 진행 수량과 경계를 보존한다 — ' + kind, () => {
    const opening = normalize({ before: '0', after: '1', tid: 'old' });
    opening.timeMs--;
    const prior = reduceHistorySamples({ fills: [opening], covered }).progress;
    assert.equal(prior.statsSignedQty, '1');
    const { edges } = scenario(kind, 10000);
    const result = reduceHistorySamples({ fills: shuffle(edges, 7).map(normalize), covered, prior });
    assert.equal(result.reason, 'CHAIN_UNCONFIRMED');
    assert.equal(result.completedSamples.length, 0);
    assert.deepEqual(result.progress, prior);
  });
}

test('6~10,000건에서 양수·음수 잔량과 분기 수를 바꿔도 원래 경로를 복원한다', () => {
  for (const size of [6, 10, 30, 32, 34, 50, 100, 1000, 5000, 10000]) {
    for (const count of new Set([1, 2, Math.floor(size / 3)])) {
      const { edges } = scenario('unique', size, count);
      for (const sign of [1, -1]) {
        const expected = edges.map(edge => ({ ...edge,
          before: String(sign * Number(edge.before)), after: String(sign * Number(edge.after)) }));
        for (const seed of [20, 30, 50, 70, 90]) {
          const actual = orderGroup(shuffle(expected, seed), '0');
          assert.deepEqual(actual.ordered, expected);
        }
      }
    }
  }
});
