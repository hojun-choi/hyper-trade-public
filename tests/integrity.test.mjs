import test from 'node:test';
import assert from 'node:assert/strict';
import { fill, normalize, start, reduce } from '../benchmarks/fixture.mjs';

const calculate = rows => reduce({ fills: rows.map(normalize), provedEnded: true });
const open = fill(start, 1);
const close = fill(start + 1, 2, 'BTC', false);
const reopen = { ...fill(start + 1, 3), qty: '2' };

test('같은 시각에 재진입이 먼저 도착해도 이전 수량 1에서 청산을 먼저 연결한다', () => {
  const result = calculate([open, reopen, close]);
  assert.equal(result.completedSamples.length, 1);
  assert.equal(result.progress.statsSignedQty, '2');
  assert.deepEqual(result, calculate([open, close, reopen]));
});

test('다른 시각 사이의 잔량 불일치는 해당 포지션만 제외한다', () => {
  const rows = [open, { ...close, signedQtyBefore: '2', qty: '2' },
    fill(start + 2, 3), fill(start + 3, 4, 'BTC', false)];
  const result = calculate(rows);
  assert.equal(result.completedSamples.length, 1);
  assert.equal(result.completedSamples[0].firstFill.tid, '3');
  assert.equal(result.progress.statsSignedQty, '0');
});

test('두 왕복의 순서를 바꿀 수 있으면 확정을 보류한다', () => {
  const result = calculate([{ ...open, time: start + 1 }, reopen, close,
    { ...close, tid: '4', signedQtyBefore: '2', qty: '2' }]);
  assert.equal(result.reason, 'CHAIN_UNCONFIRMED');
  assert.equal(result.completedSamples.length, 0);
  assert.equal(result.progress.statsBoundary, null);
});
