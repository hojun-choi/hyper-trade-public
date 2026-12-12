import test from 'node:test';
import assert from 'node:assert/strict';
import { RestAdmissionGate } from '../src/scheduler/rest-admission-gate.mjs';

test('일반 요청 여덟 건이 960을 써도 추적 요청은 전역 예산에서 전송할 수 있다', async t => {
  let clock = 0;
  const gate = new RestAdmissionGate({ monoNow: () => clock });
  t.after(() => gate.close());
  for (let i = 0; i < 8; i++) {
    const { permit } = await gate.acquire({ weight: 120 });
    assert.ok(gate.commit(permit).ok);
    assert.ok(gate.settle(permit, { actualWeight: 120, definitive: true }));
  }
  assert.equal(gate.tryAcquire({ weight: 120 }).ok, false);
  const abort = new AbortController();
  const waiting = gate.acquire({ weight: 120, signal: abort.signal });
  assert.equal(gate.snapshot().waiters.general, 1);
  const priority = gate.tryAcquire({ lane: 'priority', weight: 2 });
  assert.ok(priority.ok);
  assert.ok(gate.commit(priority.permit).ok);
  gate.settle(priority.permit, { actualWeight: 2, definitive: true });
  assert.equal(gate.snapshot().used_global_weight, 962);
  abort.abort();
  assert.equal((await waiting).ok, false);
  clock += 60_001;
  assert.equal(gate.snapshot().used_global_weight, 0);
});

test('최대 120을 예약하고 21행이면 22만 사용한다. 같은 허가는 재사용할 수 없다', t => {
  const gate = new RestAdmissionGate();
  t.after(() => gate.close());
  const { permit } = gate.tryAcquire({ weight: 120 });
  assert.equal(gate.snapshot().reserved_global_weight, 120);
  assert.ok(gate.commit(permit).ok);
  assert.ok(gate.settle(permit, { actualWeight: 22, definitive: true }));
  assert.equal(gate.snapshot().used_global_weight, 22);
  assert.equal(gate.snapshot().reserved_global_weight, 0);
  assert.equal(gate.commit(permit).ok, false);
});

test('전송 직전 429를 받으면 기존 허가와 새 우선 요청 모두 차단한다', t => {
  const gate = new RestAdmissionGate();
  t.after(() => gate.close());
  const { permit } = gate.tryAcquire({ weight: 2 });
  gate.noteRateLimit(5000);
  assert.equal(gate.commit(permit).ok, false);
  gate.release(permit);
  assert.equal(gate.tryAcquire({ lane: 'priority', weight: 2 }).ok, false);
});
