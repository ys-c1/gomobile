// Package loc 做定位采样：按时间间隔与距离过滤，兼顾精度与耗电。
package loc

import "gomobile/internal/model"

// Sampler 决定一个采样点要不要上报。
type Sampler struct {
	MinIntervalMS int64
	MinDistanceM  float64
	MinAccuracyM  float64
	last          *model.Fix
}

// New 建采样器。
func New(minIntervalMS int64, minDistanceM, minAccuracyM float64) (*Sampler, error) {
	if minIntervalMS < 0 || minDistanceM < 0 || minAccuracyM < 0 {
		return nil, model.ErrBadOption
	}
	return &Sampler{MinIntervalMS: minIntervalMS, MinDistanceM: minDistanceM, MinAccuracyM: minAccuracyM}, nil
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

// ShouldEmit 返回是否上报，以及不上报的原因。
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

// Reset 清掉上次采样。
func (s *Sampler) Reset() { s.last = nil }
