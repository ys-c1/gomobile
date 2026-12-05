// 本文件对比两种回包配对方式：按到达顺序配对（旧做法）与按请求号配对。
package bridge

// Pair 是一次请求号与回包号的配对。
type Pair struct {
	Req   int
	Reply int
}

// PairByOrder 按到达顺序把回包依次配给按发送顺序排列的请求号。
// 这正是“回包按请求顺序到达”假设的写法：第 i 个回包属于第 i 个请求。
func PairByOrder(issued, arrived []int) []Pair {
	n := len(issued)
	if len(arrived) < n {
		n = len(arrived)
	}
	pairs := make([]Pair, 0, n)
	for i := 0; i < n; i++ {
		pairs = append(pairs, Pair{Req: issued[i], Reply: arrived[i]})
	}
	return pairs
}

// Mismatches 统计配对中“回包号不等于请求号”的条数。
func Mismatches(pairs []Pair) int {
	bad := 0
	for _, p := range pairs {
		if p.Req != p.Reply {
			bad++
		}
	}
	return bad
}

// MismatchRatio 是错配占比（错配条数 / 配对条数）。
func MismatchRatio(pairs []Pair) float64 {
	if len(pairs) == 0 {
		return 0
	}
	return float64(Mismatches(pairs)) / float64(len(pairs))
}

// PairByNumber 按请求号配对：回包 r 只会配给请求号恰为 r 的那次请求。
// 第二个返回值是找不到请求号的回包数（迟到的回包在号段被回收后即落在这里）。
func PairByNumber(issued, arrived []int) ([]Pair, int) {
	outstanding := make(map[int]bool, len(issued))
	for _, n := range issued {
		outstanding[n] = true
	}
	pairs := make([]Pair, 0, len(arrived))
	orphans := 0
	for _, r := range arrived {
		if outstanding[r] {
			pairs = append(pairs, Pair{Req: r, Reply: r})
			delete(outstanding, r)
			continue
		}
		orphans++
	}
	return pairs, orphans
}
