package history

import (
	"fmt"
	"testing"
)

func int64Ptr(value int64) *int64 {
	return &value
}

func chainFills(size int) []*Fill {
	fills := make([]*Fill, 0, size)
	for i := 0; i < size; i++ {
		fills = append(fills, &Fill{
			ID:     fmt.Sprintf("f%03d", i),
			TimeMs: 1000,
			Before: int64(i),
			After:  int64(i + 1),
		})
	}
	return fills
}

func reversedFills(fills []*Fill) []*Fill {
	out := make([]*Fill, len(fills))
	for i := range fills {
		out[i] = fills[len(fills)-1-i]
	}
	return out
}

func fillIDs(fills []*Fill) []string {
	out := make([]string, len(fills))
	for i, fill := range fills {
		out[i] = fill.ID
	}
	return out
}

func TestOrderUniquePath(t *testing.T) {
	anchor := int64(0)
	for _, size := range []int{1, 2, 8, 32, 33, 64, 256} {
		chain := chainFills(size)
		cases := []struct {
			name  string
			input []*Fill
		}{
			{"정순", chain},
			{"역순", reversedFills(chain)},
		}
		for _, tc := range cases {
			t.Run(fmt.Sprintf("size_%d_%s", size, tc.name), func(t *testing.T) {
				got := Order(tc.input, &anchor)
				if got == nil {
					t.Fatalf("size=%d 유일 사슬 복원 실패", size)
				}
				if got.StartQty != 0 {
					t.Fatalf("size=%d 시작 잔량=%d", size, got.StartQty)
				}
				if len(got.Ordered) != size {
					t.Fatalf("size=%d 복원 길이=%d", size, len(got.Ordered))
				}
				for i := range chain {
					if got.Ordered[i] != chain[i] {
						t.Fatalf("size=%d 위치 %d 순서 불일치: got=%s want=%s", size, i, got.Ordered[i].ID, chain[i].ID)
					}
				}
			})
		}

		// 열린 경로는 기준 잔량이 없어도 차수로 시작 수량을 정한다.
		got := Order(reversedFills(chain), nil)
		if got == nil || got.StartQty != 0 || len(got.Ordered) != size {
			t.Fatalf("size=%d 기준 없는 열린 경로 복원 실패: %#v", size, got)
		}
		for i := range chain {
			if got.Ordered[i] != chain[i] {
				t.Fatalf("size=%d 기준 없는 경로 위치 %d 순서 불일치", size, i)
			}
		}
	}
}

func TestOrderClosedPathAndSingleFill(t *testing.T) {
	fills := []*Fill{
		{ID: "e20", TimeMs: 1000, Before: 2, After: 0},
		{ID: "e01", TimeMs: 1000, Before: 0, After: 1},
		{ID: "e12", TimeMs: 1000, Before: 1, After: 2},
	}

	anchor0 := int64(0)
	got := Order(fills, &anchor0)
	if got == nil {
		t.Fatal("기준 잔량이 있는 닫힌 경로 복원 실패")
	}
	if got.StartQty != 0 {
		t.Fatalf("닫힌 경로 시작 잔량=%d", got.StartQty)
	}
	wantFrom0 := []string{"e01", "e12", "e20"}
	if fmt.Sprint(fillIDs(got.Ordered)) != fmt.Sprint(wantFrom0) {
		t.Fatalf("기준 0 닫힌 경로 순서=%v want=%v", fillIDs(got.Ordered), wantFrom0)
	}

	anchor1 := int64(1)
	gotFrom1 := Order(fills, &anchor1)
	if gotFrom1 == nil || gotFrom1.StartQty != 1 {
		t.Fatalf("기준 1 닫힌 경로 복원 실패: %#v", gotFrom1)
	}
	wantFrom1 := []string{"e12", "e20", "e01"}
	if fmt.Sprint(fillIDs(gotFrom1.Ordered)) != fmt.Sprint(wantFrom1) {
		t.Fatalf("기준 1 닫힌 경로 순서=%v want=%v", fillIDs(gotFrom1.Ordered), wantFrom1)
	}

	// 닫힌 경로는 직전 잔량이 없으면 시작을 정할 수 없다.
	if Order(fills, nil) != nil {
		t.Fatal("기준 없는 닫힌 경로를 유일 경로로 확정했습니다")
	}

	// 단일 체결은 이전 잔량에서 시작한다.
	single := []*Fill{{ID: "only", TimeMs: 1000, Before: -2, After: 3}}
	gotSingle := Order(single, nil)
	if gotSingle == nil || gotSingle.StartQty != -2 || len(gotSingle.Ordered) != 1 || gotSingle.Ordered[0] != single[0] {
		t.Fatalf("단일 체결 복원 실패: %#v", gotSingle)
	}
}

func TestOrderRejectsAmbiguousAndDisconnected(t *testing.T) {
	zero := int64(0)
	cases := []struct {
		name   string
		fills  []*Fill
		anchor *int64
	}{
		{
			name: "같은 간선 중복",
			fills: []*Fill{
				{ID: "a", Before: 0, After: 1},
				{ID: "b", Before: 0, After: 1},
			},
			anchor: &zero,
		},
		{
			name: "분기 잔량 불일치",
			fills: []*Fill{
				{ID: "a", Before: 0, After: 1},
				{ID: "b", Before: 0, After: 2},
			},
			anchor: &zero,
		},
		{
			name: "두 순환이 공유하는 분기",
			fills: []*Fill{
				{ID: "a", Before: 0, After: 1},
				{ID: "b", Before: 1, After: 0},
				{ID: "c", Before: 0, After: 2},
				{ID: "d", Before: 2, After: 0},
			},
			anchor: &zero,
		},
		{
			name: "단절된 추가 순환",
			fills: []*Fill{
				{ID: "a", Before: 0, After: 1},
				{ID: "b", Before: 1, After: 2},
				{ID: "c", Before: 5, After: 6},
				{ID: "d", Before: 6, After: 5},
			},
			anchor: &zero,
		},
		{
			name: "끊긴 사슬",
			fills: []*Fill{
				{ID: "a", Before: 0, After: 1},
				{ID: "b", Before: 2, After: 3},
			},
			anchor: &zero,
		},
		{
			name: "고립된 두 경로",
			fills: []*Fill{
				{ID: "a", Before: 0, After: 1},
				{ID: "b", Before: 1, After: 2},
				{ID: "c", Before: 10, After: 11},
				{ID: "d", Before: 11, After: 12},
			},
			anchor: &zero,
		},
		{
			name: "기준 없는 닫힌 경로",
			fills: []*Fill{
				{ID: "a", Before: 0, After: 1},
				{ID: "b", Before: 1, After: 0},
			},
			anchor: nil,
		},
	}
	for _, tc := range cases {
		for _, reverse := range []bool{false, true} {
			name := tc.name
			if reverse {
				name += "_역순입력"
			}
			t.Run(name, func(t *testing.T) {
				input := tc.fills
				if reverse {
					input = reversedFills(tc.fills)
				}
				if got := Order(input, tc.anchor); got != nil {
					t.Fatalf("복수 경로 또는 단절 입력을 확정했습니다: %v", fillIDs(got.Ordered))
				}
			})
		}
	}
}

type directedEdge struct {
	before int64
	after  int64
}

// bruteOrder는 모든 순열을 직접 확인해 유일한 연속 사슬만 반환한다.
// 작은 그래프에서 Order의 판정과 순서를 대조하기 위한 느린 기준 구현이다.
func bruteOrder(fills []*Fill, anchor *int64) ([]*Fill, bool) {
	n := len(fills)
	if n == 0 {
		return nil, false
	}
	balance := make(map[int64]int)
	for _, fill := range fills {
		balance[fill.Before]++
		balance[fill.After]--
	}
	var head *int64
	for qty, value := range balance {
		if value == 0 || value == -1 {
			continue
		}
		if value != 1 || head != nil {
			return nil, false
		}
		q := qty
		head = &q
	}
	var start int64
	if n == 1 {
		start = fills[0].Before
	} else if head != nil {
		start = *head
	} else if anchor != nil {
		start = *anchor
	} else {
		return nil, false
	}

	var unique []*Fill
	count := 0
	used := make([]bool, n)
	perm := make([]*Fill, 0, n)
	var walk func()
	walk = func() {
		if len(perm) == n {
			if perm[0].Before != start {
				return
			}
			for i := 1; i < n; i++ {
				if perm[i].Before != perm[i-1].After {
					return
				}
			}
			count++
			if count == 1 {
				unique = append([]*Fill(nil), perm...)
			}
			return
		}
		for i := 0; i < n; i++ {
			if used[i] {
				continue
			}
			used[i] = true
			perm = append(perm, fills[i])
			walk()
			perm = perm[:len(perm)-1]
			used[i] = false
		}
	}
	walk()
	if count == 1 {
		return unique, true
	}
	return nil, false
}

func indexPermutations(n int) [][]int {
	result := make([][]int, 0)
	used := make([]bool, n)
	current := make([]int, 0, n)
	var walk func()
	walk = func() {
		if len(current) == n {
			result = append(result, append([]int(nil), current...))
			return
		}
		for i := 0; i < n; i++ {
			if used[i] {
				continue
			}
			used[i] = true
			current = append(current, i)
			walk()
			current = current[:len(current)-1]
			used[i] = false
		}
	}
	walk()
	return result
}

func permutedFills(fills []*Fill, order []int) []*Fill {
	out := make([]*Fill, len(order))
	for i, index := range order {
		out[i] = fills[index]
	}
	return out
}

func TestOrderExhaustiveSmallGraphs(t *testing.T) {
	// 정점 0,1,2 사이의 모든 방향 간선을 후보로 두고, 중복을 허용한
	// 1~3개 간선 조합 전체를 입력 순서와 기준 잔량까지 바꿔 대조한다.
	var candidates []directedEdge
	for before := int64(0); before < 3; before++ {
		for after := int64(0); after < 3; after++ {
			candidates = append(candidates, directedEdge{before: before, after: after})
		}
	}
	var combinations [][]directedEdge
	for size := 1; size <= 3; size++ {
		var build func(start int, current []directedEdge)
		build = func(start int, current []directedEdge) {
			if len(current) == size {
				combinations = append(combinations, append([]directedEdge(nil), current...))
				return
			}
			for i := start; i < len(candidates); i++ {
				next := append(append([]directedEdge(nil), current...), candidates[i])
				build(i, next)
			}
		}
		build(0, nil)
	}

	permutations := map[int][][]int{
		1: indexPermutations(1),
		2: indexPermutations(2),
		3: indexPermutations(3),
	}
	anchors := []*int64{nil, int64Ptr(-1), int64Ptr(0), int64Ptr(1), int64Ptr(2)}
	checked := 0

	for _, combo := range combinations {
		fills := make([]*Fill, len(combo))
		edges := ""
		for i, edge := range combo {
			fills[i] = &Fill{
				ID:     fmt.Sprintf("e%d", i),
				TimeMs: 1000,
				Before: edge.before,
				After:  edge.after,
			}
			if i > 0 {
				edges += ","
			}
			edges += fmt.Sprintf("%d->%d", edge.before, edge.after)
		}
		for _, anchor := range anchors {
			wantOrder, wantUnique := bruteOrder(fills, anchor)
			for _, perm := range permutations[len(fills)] {
				input := permutedFills(fills, perm)
				got := Order(input, anchor)
				anchorText := "nil"
				if anchor != nil {
					anchorText = fmt.Sprintf("%d", *anchor)
				}
				if wantUnique {
					if got == nil {
						t.Fatalf("edges=[%s] anchor=%s input=%v 완전탐색은 유일 경로 %v를 찾았지만 Order가 거절했습니다",
							edges, anchorText, perm, fillIDs(wantOrder))
					}
					if len(got.Ordered) != len(wantOrder) {
						t.Fatalf("edges=[%s] anchor=%s input=%v 길이 불일치: got=%d want=%d",
							edges, anchorText, perm, len(got.Ordered), len(wantOrder))
					}
					for i := range wantOrder {
						if got.Ordered[i] != wantOrder[i] {
							t.Fatalf("edges=[%s] anchor=%s input=%v 순서 불일치: got=%v want=%v",
								edges, anchorText, perm, fillIDs(got.Ordered), fillIDs(wantOrder))
						}
					}
				} else if got != nil {
					t.Fatalf("edges=[%s] anchor=%s input=%v 완전탐색은 유일 경로가 없는데 Order가 %v를 반환했습니다",
						edges, anchorText, perm, fillIDs(got.Ordered))
				}
				checked++
			}
		}
	}
	if checked == 0 {
		t.Fatal("완전탐색 대조 사례가 없습니다")
	}
}

func dedupeByID(fills []*Fill) []*Fill {
	seen := make(map[string]struct{}, len(fills))
	out := make([]*Fill, 0, len(fills))
	for _, fill := range fills {
		if _, exists := seen[fill.ID]; exists {
			continue
		}
		seen[fill.ID] = struct{}{}
		out = append(out, fill)
	}
	return out
}

func TestOrderPageBoundaryOverlapAndDuplicate(t *testing.T) {
	anchor := int64(0)
	chain := chainFills(6)
	// 페이지 경계 체결 f003이 두 페이지에 모두 포함된 상황이다.
	page1 := append([]*Fill(nil), chain[:4]...)
	page2 := append([]*Fill(nil), chain[3:]...)
	combined := append(append([]*Fill(nil), page1...), page2...)

	if got := Order(combined, &anchor); got != nil {
		t.Fatalf("페이지 경계 겹침 체결을 중복 제거 없이 확정했습니다: %v", fillIDs(got.Ordered))
	}

	deduped := dedupeByID(combined)
	got := Order(deduped, &anchor)
	if got == nil || len(got.Ordered) != len(chain) {
		t.Fatalf("페이지 겹침 중복 제거 후 복원 실패: %#v", got)
	}
	if got.StartQty != 0 {
		t.Fatalf("페이지 겹침 중복 제거 후 시작 잔량=%d", got.StartQty)
	}
	for i := range chain {
		if got.Ordered[i] != chain[i] {
			t.Fatalf("페이지 겹침 중복 제거 후 위치 %d 순서 불일치", i)
		}
	}

	// 서로 다른 ID라도 같은 before/after 간선이 두 번 들어오면 복수 경로다.
	duplicateEdges := []*Fill{
		{ID: "a", TimeMs: 1000, Before: 0, After: 1},
		{ID: "b", TimeMs: 1000, Before: 0, After: 1},
	}
	if got := Order(duplicateEdges, &anchor); got != nil {
		t.Fatalf("중복 간선을 확정했습니다: %v", fillIDs(got.Ordered))
	}
}

func ExampleOrder() {
	fills := []*Fill{
		{ID: "f2", TimeMs: 1000, Before: 2, After: 3},
		{ID: "f1", TimeMs: 1000, Before: 1, After: 2},
		{ID: "f0", TimeMs: 1000, Before: 0, After: 1},
	}
	anchor := int64(0)
	group := Order(fills, &anchor)
	fmt.Println(group.StartQty, group.Ordered[0].ID, group.Ordered[1].ID, group.Ordered[2].ID)
	// Output:
	// 0 f0 f1 f2
}

func ExampleOrder_ambiguous() {
	fills := []*Fill{
		{ID: "a", TimeMs: 1000, Before: 0, After: 1},
		{ID: "b", TimeMs: 1000, Before: 0, After: 1},
	}
	anchor := int64(0)
	fmt.Println(Order(fills, &anchor) == nil)
	// Output:
	// true
}

func BenchmarkOrderSameMs(b *testing.B) {
	for _, size := range []int{8, 32, 33, 256, 1000} {
		b.Run(fmt.Sprintf("fills_%d", size), func(b *testing.B) {
			chain := chainFills(size)
			input := reversedFills(chain)
			anchor := int64(0)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				got := Order(input, &anchor)
				if got == nil || len(got.Ordered) != size {
					b.Fatalf("size=%d 복원 실패", size)
				}
			}
		})
	}
}
