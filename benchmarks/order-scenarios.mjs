// 한 지갑 · 한 코인 · 한 밀리초에 속하는 정규화된 체결 묶음이다.
// 실제 시세와 독립적으로 정답을 알 수 있도록 먼저 경로를 만든 뒤 순서를 섞는다.
export function scenario(kind, size, branches = Math.floor(size / 3)) {
  if (!Number.isInteger(size) || size < 6 || size % 2) throw new RangeError('6 이상의 짝수가 필요합니다');
  const edges = [];
  const add = (a, b) => edges.push({ before: String(a), after: String(b), tid: String(edges.length + 1) });
  let cursor = 0;
  switch (kind) {
    case 'unique':
      // 각 분기에서 왕복을 먼저 마쳐야 다음 수량으로 전진할 수 있다.
      if (!Number.isInteger(branches) || branches < 1 || branches * 3 > size) {
        throw new RangeError('분기 수가 입력 크기를 벗어납니다');
      }
      for (let i = 0; i < branches; i++) {
        add(cursor, cursor + size);
        add(cursor + size, cursor);
        add(cursor, cursor + 1);
        cursor++;
      }
      break;
    case 'ambiguous':
      // 같은 0에서 시작하는 왕복들은 순서를 서로 바꿀 수 있다.
      for (let i = 1; i <= size / 2; i++) {
        add(0, i);
        add(i, 0);
      }
      break;
    case 'disconnected':
      // 차수 조건을 통과하지만 시작점에서 도달할 수 없는 별도 순환이다.
      add(size, size + 1);
      add(size + 1, size);
      break;
    case 'linear': break;
    default: throw new Error('알 수 없는 입력 유형');
  }
  while (edges.length < size) {
    add(cursor, cursor + 1);
    cursor++;
  }
  const counts = new Map();
  for (const edge of edges) counts.set(edge.before, (counts.get(edge.before) ?? 0) + 1);
  const degrees = [...counts.values()];
  return { edges, unique: kind === 'unique' || kind === 'linear',
    branchPoints: degrees.filter(n => n > 1).length, maxChoices: Math.max(...degrees) };
}

export function shuffle(edges, seed) {
  const rows = edges.slice();
  for (let i = rows.length - 1; i > 0; i--) {
    seed = (Math.imul(1664525, seed) + 1013904223) >>> 0;
    const j = Math.floor(seed * (i + 1) / 2 ** 32);
    [rows[i], rows[j]] = [rows[j], rows[i]];
  }
  return rows;
}

// 합성 잔량은 안전한 범위의 정수이며 통계 함수에는 십진 문자열로 넘긴다.
export function normalize({ before, after, tid }) {
  const delta = Number(after) - Number(before);
  return { coin: 'BTC', tid, oid: tid, timeMs: 1700000000000, signedQtyBefore: before,
    qty: String(Math.abs(delta)), side: delta > 0 ? 'BUY' : 'SELL', price: '100' };
}
