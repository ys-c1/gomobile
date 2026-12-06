package scene

// LayerRepair 是一层重建的结果与问题记录，还原报告按层输出，便于定位
// “第几层缺了什么、有没有重建、是不是复用了别的层”。
type LayerRepair struct {
	Index int
	Type  string
	// Built 表示这一层调用了一次重建函数。
	Built bool
	// Reused 表示这一层命中了同类型、同路由、同关键参数的已重建页面，
	// 没有重复建对象。
	Reused bool
	// FallbackBuild 表示该层类型没有注册重建函数，走了默认降级实现。
	FallbackBuild bool
	// BuildErr 非空表示这一层没能重建，该层是空白。
	BuildErr error
	// Missing 是该层缺失的持久化字段。
	Missing []Field
	// TopJumped 表示该层原本有滚动偏移，但还原后停在顶部。
	TopJumped bool
	// FormLost 表示该层原本有关键表单，但还原后内容不对。
	FormLost bool
}

// Report 是一次还原的完整结果。
//
// 白屏判定看栈顶：栈顶没建出来，用户第一眼看到的就是白屏。中间层重建失败
// 不会立刻白屏，但会让返回链断层，所以 BlankLayers 记录全部失败层。
type Report struct {
	Version int
	// Depth 是现场要求的栈深，Top 是应显示的层。
	Depth int
	Top   int
	// Built 是实际调用的重建次数（按实例身份去重后的层数），
	// Reused 是命中复用、没有重复重建的层数。
	Built       int
	Reused      int
	BuildFailed int
	// White 表示栈顶层没有可用页面。
	White bool
	// BlankLayers 是重建失败、界面空白的层下标。
	BlankLayers []int
	// LayerJumps 是有滚动偏移却停在顶部的层数。
	LayerJumps int
	// LayerFormsLost 是关键表单内容丢失的层数。
	LayerFormsLost int
	// Pages 按层给出重建后的页面；无法重建的层为 nil。
	Pages []Page
	// Layers 按层给出重建过程记录。
	Layers []*LayerRepair
	// TopPage 是栈顶页面，白屏时为 nil。
	TopPage Page
	// Skipped 是本次还原刻意屏蔽的持久化字段（用于缺字段实验）。
	Skipped []Field
	// Err 是本次还原遇到的第一个错误；中间层失败后仍会继续重建其余层，
	// 以便报告覆盖整条栈。
	Err error
}

// LayerMismatch 返回没能按现场重建的层的下标。
func (r *Report) LayerMismatch() []int {
	if r == nil {
		return nil
	}
	out := make([]int, 0, r.BuildFailed)
	for _, rec := range r.Layers {
		if rec.BuildErr != nil {
			out = append(out, rec.Index)
		}
	}
	return out
}

// MissingField 报告某字段在本次还原中有多少层缺失。
func (r *Report) MissingField(f Field) int {
	n := 0
	for _, rec := range r.Layers {
		for _, m := range rec.Missing {
			if m == f {
				n++
			}
		}
	}
	return n
}

func newReport(view *Scene, skipped []Field) *Report {
	rep := &Report{Version: Version, Skipped: append([]Field(nil), skipped...)}
	if view != nil {
		rep.Depth = len(view.Layers)
		rep.Top = view.Top
	}
	return rep
}
