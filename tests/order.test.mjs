import test from 'node:test';
import assert from 'node:assert/strict';
import { orderGroup, graphOrder } from '../src/history/history-order.mjs';
import { reduceHistorySamples } from '../src/history/history-samples.mjs';

// 작은 입력의 정답은 그래프 알고리즘과 독립적으로 모든 체결 순서를 열거해 구한다.
function oracle(fills, anchor) {
  const paths = [];
  function walk(left, path) {
    if (!left.length) return paths.push(path);
    for (const edge of left) {
      if (path.length && path.at(-1).after !== edge.before) continue;
      walk(left.filter(item => item !== edge), [...path, edge]);
    }
  }
  walk(fills, []);
  const anchored = paths.filter(path => path[0].before === anchor);
  const candidates = anchored.length ? anchored : paths;
  return candidates.length === 1 ? candidates[0] : null;
}

test('세 수량 사이의 1~5건 묶음에서 완전탐색과 일치한다', () => {
  const values = ['0', '1', '-1'];
  const edges = values.flatMap(before => values.map(after => ({before, after})));
  function visit(fills, min) {
    if (fills.length) {
      for (const anchor of [null, ...values]) {
        const expected = oracle(fills, anchor);
        for (const fn of [orderGroup, graphOrder]) {
          const result = fn(fills, anchor);
          if (!expected) assert.equal(result, null);
          else {
            assert.equal(result.startQty, expected[0].before);
            assert.equal(result.ordered.length, expected.length);
            expected.forEach((edge, i) => assert.equal(result.ordered[i], edge));
          }
        }
      }
    }
    if (fills.length < 5) {
      for (let i = min; i < edges.length; i++) visit([...fills, { ...edges[i] }], i);
    }
  }
  visit([], 0);
});

test('같은 시각의 진입과 종료, 재진입은 입력 순열과 방향에 상관없이 같은 통계를 만든다', () => {
  for (const sign of [1, -1]) {
    const edges = [[0, 1], [1, 0], [0, 2]].map(([before, after], i) => ({
      coin: 'BTC', timeMs: 1000, tid: String(i + 1), oid: String(i + 1), price: '100',
      signedQtyBefore: String(before * sign), qty: String(Math.abs(after - before)),
      side: (after - before) * sign > 0 ? 'BUY' : 'SELL',
    }));
    for (const order of ['012', '021', '102', '120', '201', '210']) {
      const fills = [...order].map(i => edges[i]);
      const result = reduceHistorySamples({ fills, covered: {complete: true, provedEnded: true} });
      assert.equal(result.completedSamples.length, 1);
      assert.equal(result.completedSamples[0].firstFill.tid, '1');
      assert.equal(result.progress.statsSignedQty, String(sign * 2));
      assert.equal(result.progress.statsInitialOid, '3');
    }
  }
});

test('긴 경로는 재귀 없이 연결하고 별개의 순환이 떨어져 있으면 보류한다', () => {
  const fills = Array.from({ length: 10000 }, (_, i) => ({ before: String(i), after: String(i + 1) }));
  assert.deepEqual(orderGroup([...fills].reverse(), '0').ordered, fills);
  assert.equal(orderGroup([...fills, { before: '-1', after: '-1' }], '0'), null);
});

test('직접 연결과 그래프 순회의 전환 경계에서 순서와 분기를 동일하게 판정한다', () => {
  for (const n of [31, 32, 33]) {
    const chain = Array.from({ length: n }, (_, i) => ({ before: String(i), after: String(i + 1) }));
    assert.deepEqual(orderGroup([...chain].reverse(), '0').ordered, chain);
    const branch = [...chain.slice(0, n - 2),
      { before: String(n - 2), after: '0' }, { before: '0', after: '-1' }];
    assert.deepEqual(orderGroup([...branch].reverse(), '0').ordered, branch);
  }
});
