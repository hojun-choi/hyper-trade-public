// before와 after는 같은 정밀도로 정규화된 수량 문자열이다.
// 작은 묶음은 직전 잔량에 맞는 체결을 한 건씩 잇는다. 분기나 단절은 전체 경로로 판단한다.
function directPath(fills, anchor) {
  const ordered = [];
  let used = 0;
  let cursor = anchor;
  while (ordered.length < fills.length) {
    let match = -1;
    for (let i = 0; i < fills.length; i++) {
      if ((used & (1 << i)) || fills[i].before !== cursor) continue;
      if (match !== -1) return null;
      match = i;
    }
    if (match === -1) return null;
    used |= 1 << match;
    ordered.push(fills[match]);
    cursor = fills[match].after;
  }
  return ordered;
}

// 히어홀처 순회. 더 나갈 수 없는 지점부터 뒤에 놓으면 먼저 만난 막다른 길도
// 다른 왕복 체결 뒤에 붙는다. 직접 스택을 사용해 재귀 깊이를 제한하지 않는다.
function trail(graph, start, reverse) {
  const stack = [];
  const result = [];
  let node = start;
  while (true) {
    if (node.index < node.edges.length) {
      const index = node.index++;
      const edge = node.edges[reverse ? node.edges.length - 1 - index : index];
      stack.push(edge);
      node = graph.get(edge.after);
    } else if (stack.length) {
      const edge = stack.pop();
      result.push(edge);
      node = graph.get(edge.before);
    } else {
      return result.reverse();
    }
  }
}

export function graphOrder(fills, anchor) {
  const graph = new Map();
  function vertex(qty) {
    let node = graph.get(qty);
    if (!node) {
      node = { edges: [], balance: 0, index: 0 };
      graph.set(qty, node);
    }
    return node;
  }
  let branched = false;
  for (const fill of fills) {
    const node = vertex(fill.before);
    node.edges.push(fill);
    if (node.edges.length > 1) branched = true;
    node.balance++;
    vertex(fill.after).balance--;
  }

  // 열린 경로는 나가는 체결이 하나 더 많은 수량이 시작이다.
  // 닫힌 경로는 직전 수량 없이는 시작을 정할 수 없다.
  let head = null;
  for (const [qty, node] of graph) {
    if (node.balance === 0 || node.balance === -1) continue;
    if (node.balance !== 1 || head !== null) return null;
    head = qty;
  }
  const startQty = fills.length === 1 ? fills[0].before : head ?? anchor;
  const start = graph.get(startQty);
  if (!start) return null;
  const ordered = trail(graph, start, false);
  if (ordered.length !== fills.length) return null;
  let cursor = startQty;
  for (const edge of ordered) {
    if (edge.before !== cursor) return null;
    cursor = edge.after;
  }

  // 입력 위치를 서로 다른 비교용 라벨로만 쓴다. 인접 간선을 정순과 역순으로
  // 소비한 최소·최대 경로가 각 체결까지 같아야 순서가 유일하다.
  if (branched) {
    for (const node of graph.values()) node.index = 0;
    const other = trail(graph, start, true);
    if (other.length !== ordered.length || ordered.some((edge, i) => edge !== other[i])) return null;
  }
  return { ordered, startQty };
}

export function orderGroup(fills, anchor) {
  if (fills.length === 1) return { ordered: fills, startQty: fills[0].before };
  // 사용한 체결을 32비트 마스크 하나에 기록할 수 있는 범위에서만 직접 잇는다.
  if (anchor !== null && fills.length <= 32) {
    const ordered = directPath(fills, anchor);
    if (ordered) return { ordered, startQty: anchor };
  }
  return graphOrder(fills, anchor);
}
