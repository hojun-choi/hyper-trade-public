// Package history는 같은 밀리초 체결 묶음의 수량 사슬 순서를 판별하는
// 독립 실행 예제다.
//
// 이 파일은 제품 internal/history/order.go의 알고리즘을 공개 문서 독자가
// 읽고 실행할 수 있도록 옮긴 발췌·축소본이다. 실제 구현과의 차이는 다음과 같다.
//   - 제품은 이미 같은 정밀도로 정규화된 십진 수량 문자열을 비교한다. 예제는
//     값의 동등성만 필요하므로 before/after를 int64 정수 단위로 다룬다.
//   - preparedFill의 시각·가격·수량·방향·원문 수량 등 순서 판별과 무관한
//     필드는 제거하고, 예제 확인용 ID와 TimeMs만 남겼다.
//   - 수신 단계의 페이지 경계 중복 제거, 체인 확정, 오류 코드 처리는 제외했다.
//     페이지 겹침과 중복의 영향은 order_test.go에서 별도 예제로 보여 준다.
//   - directPath, trail, GraphOrder, orderGroup의 순서 판별 로직은 보존했다.
//     공개 진입점 Order는 orderGroup을 그대로 호출한다.
package history

// Fill은 같은 밀리초 묶음에 들어온 체결 한 건이다.
// Before와 After는 그 체결 직전·직후의 정수 단위 잔량이다.
// TimeMs와 ID는 예제 확인용이며 순서 판별 계산에는 쓰지 않는다.
type Fill struct {
	ID     string
	TimeMs int64
	Before int64
	After  int64
}

// OrderedGroup은 유일하게 복원된 체결 순서와 시작 잔량이다.
type OrderedGroup struct {
	Ordered  []*Fill
	StartQty int64
}

// directPath는 작은 묶음을 직전 잔량에 맞춰 한 건씩 잇는다.
func directPath(fills []*Fill, anchor int64) *OrderedGroup {
	ordered := make([]*Fill, 0, len(fills))
	var used uint64
	cursor := anchor
	for len(ordered) < len(fills) {
		match := -1
		for i := 0; i < len(fills); i++ {
			if used&(uint64(1)<<uint(i)) != 0 || fills[i].Before != cursor {
				continue
			}
			if match != -1 {
				return nil
			}
			match = i
		}
		if match == -1 {
			return nil
		}
		used |= uint64(1) << uint(match)
		ordered = append(ordered, fills[match])
		cursor = fills[match].After
	}
	return &OrderedGroup{Ordered: ordered, StartQty: anchor}
}

type orderVertex struct {
	qty     int64
	edges   []*Fill
	balance int
	index   int
}

type orderGraph struct {
	byQty map[int64]*orderVertex
	order []*orderVertex
}

func newOrderGraph() *orderGraph {
	return &orderGraph{byQty: make(map[int64]*orderVertex)}
}

func (g *orderGraph) vertex(qty int64) *orderVertex {
	if node, ok := g.byQty[qty]; ok {
		return node
	}
	node := &orderVertex{qty: qty}
	g.byQty[qty] = node
	g.order = append(g.order, node)
	return node
}

func (g *orderGraph) get(qty int64) *orderVertex {
	return g.byQty[qty]
}

// trail은 히어홀처 순회로 직접 스택을 사용해 재귀 깊이를 제한하지 않는다.
func trail(graph *orderGraph, start *orderVertex, reverse bool) []*Fill {
	stack := make([]*Fill, 0)
	result := make([]*Fill, 0)
	node := start
	for {
		if node != nil && node.index < len(node.edges) {
			index := node.index
			node.index++
			edgeIndex := index
			if reverse {
				edgeIndex = len(node.edges) - 1 - index
			}
			edge := node.edges[edgeIndex]
			stack = append(stack, edge)
			node = graph.get(edge.After)
		} else if len(stack) > 0 {
			edge := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			result = append(result, edge)
			node = graph.get(edge.Before)
		} else {
			for i, j := 0, len(result)-1; i < j; i, j = i+1, j-1 {
				result[i], result[j] = result[j], result[i]
			}
			return result
		}
	}
}

// GraphOrder는 같은 밀리초 체결 그래프에서 수량 사슬 순서가 유일한지 판별한다.
// 유일한 경로가 없으면 nil을 반환한다.
func GraphOrder(fills []*Fill, anchor *int64) *OrderedGroup {
	graph := newOrderGraph()
	branched := false
	for _, fill := range fills {
		node := graph.vertex(fill.Before)
		node.edges = append(node.edges, fill)
		if len(node.edges) > 1 {
			branched = true
		}
		node.balance++
		graph.vertex(fill.After).balance--
	}

	// 열린 경로는 나가는 체결이 하나 더 많은 수량이 시작이다.
	// 닫힌 경로는 직전 수량 없이는 시작을 정할 수 없다.
	var head *int64
	for _, node := range graph.order {
		if node.balance == 0 || node.balance == -1 {
			continue
		}
		if node.balance != 1 || head != nil {
			return nil
		}
		qty := node.qty
		head = &qty
	}
	var startQty int64
	if len(fills) == 1 {
		startQty = fills[0].Before
	} else if head != nil {
		startQty = *head
	} else if anchor != nil {
		startQty = *anchor
	} else {
		return nil
	}
	start := graph.get(startQty)
	if start == nil {
		return nil
	}
	ordered := trail(graph, start, false)
	if len(ordered) != len(fills) {
		return nil
	}
	cursor := startQty
	for _, edge := range ordered {
		if edge.Before != cursor {
			return nil
		}
		cursor = edge.After
	}

	// 입력 위치를 서로 다른 비교용 라벨로만 쓴다. 인접 간선을 정순과 역순으로
	// 소비한 최소·최대 경로가 각 체결까지 같아야 순서가 유일하다.
	if branched {
		for _, node := range graph.order {
			node.index = 0
		}
		other := trail(graph, start, true)
		if len(other) != len(ordered) {
			return nil
		}
		for i := range ordered {
			if ordered[i] != other[i] {
				return nil
			}
		}
	}
	return &OrderedGroup{Ordered: ordered, StartQty: startQty}
}

func orderGroup(fills []*Fill, anchor *int64) *OrderedGroup {
	if len(fills) == 1 {
		out := make([]*Fill, len(fills))
		copy(out, fills)
		return &OrderedGroup{Ordered: out, StartQty: fills[0].Before}
	}
	// 사용한 체결을 32비트 마스크 하나에 기록할 수 있는 범위에서만 직접 잇는다.
	if anchor != nil && len(fills) <= 32 {
		if ordered := directPath(fills, *anchor); ordered != nil {
			return ordered
		}
	}
	return GraphOrder(fills, anchor)
}

// Order는 같은 밀리초 체결 묶음의 순서를 복원한다.
// 해석이 하나로 정해지지 않으면 nil을 반환한다.
// anchor는 닫힌 경로나 첫 묶음의 직전 잔량이며, 열린 경로에서는 시작 잔량을
// 그래프의 차수로 정한다.
func Order(fills []*Fill, anchor *int64) *OrderedGroup {
	return orderGroup(fills, anchor)
}
