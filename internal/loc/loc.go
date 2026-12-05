// Package loc 做定位采样：按时间间隔与距离过滤，兼顾精度与耗电。
// 采样上报会刷新地图上的定位点（界面状态），高频且只关心最新位置，
// 经主线程的合并队列派发：排队期间同 key 折叠为最新一帧，不挤占主线程。
package loc

import "gomobile/internal/model"

import "gomobile/internal/thread"

// emitKey 是定位上报在主线程队列中的合并键。多数据源时可按源名扩展。
const emitKey = "loc:emit"

// Sampler 决定一个采样点要不要上报。
type Sampler struct {
	MinIntervalMS int64
	MinDistanceM  float64
	MinAccuracyM  float64
	dp            thread.Dispatcher
	last          *model.Fix
}

// New 建采样器；dp 为 nil 时回退为调用线程直接执行（仅用于无界面环境）。
func New(minIntervalMS int64, minDistanceM, minAccuracyM float64, dp thread.Dispatcher) (*Sampler, error) {
	if minIntervalMS < 0 || minDistanceM < 0 || minAccuracyM < 0 {
		return nil, model.ErrBadOption
	}
	if dp == nil {
		dp = thread.Direct{}
	}
	return &Sampler{MinIntervalMS: minIntervalMS, MinDistanceM: minDistanceM, MinAccuracyM: minAccuracyM, dp: dp}, nil
}

func distM(a, b model.Fix) float64 {
	// 小范围用平面近似：一度约一百一十一公里。
	dlat := (b.Lat - a.Lat) * 111000
	dlon := (b.Lon - a.Lon) * 111000 * 0.8
	return sqrt(dlat*dlat + dlon*dlon)
}

func sqrt(x float64) float64 {
	if x <= 0 {
		return 0
	}
	z := x
	for i := 0; i < 20; i++ {
		z = (z + x/z) / 2
	}
	return z
}

// ShouldEmit 返回是否上报，以及不上报的原因（拉取式，不碰派发器）。
func (s *Sampler) ShouldEmit(f model.Fix) (bool, string) {
	if f.AccuracyM > s.MinAccuracyM && s.MinAccuracyM > 0 {
		return false, "accuracy"
	}
	if s.last == nil {
		s.last = &f
		return true, ""
	}
	if d := f.AtMS - s.last.AtMS; d < s.MinIntervalMS {
		return false, "interval"
	}
	if d := distM(*s.last, f); d < s.MinDistanceM {
		return false, "distance"
	}
	s.last = &f
	return true, ""
}

// Feed 喂一个采样点：通过过滤才派发到主线程，且同 key 合并——
// 队列未排空时连续多个有效点只保留最新一帧，onEmit 收到的始终是最新 Fix。
// onEmit 在主线程执行；返回是否入队/合并成功（被过滤返回 false, nil）。
func (s *Sampler) Feed(f model.Fix, onEmit func(model.Fix)) error {
	ok, _ := s.ShouldEmit(f)
	if !ok {
		return nil
	}
	return s.dp.PostCoalesce(emitKey, func() { onEmit(f) })
}

// Reset 清掉上次采样。
func (s *Sampler) Reset() { s.last = nil }
