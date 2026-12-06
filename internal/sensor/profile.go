// Package sensor 做传感器采样频率的场景化治理：
//
//   - Profile 描述一个传感器通道的频率可用区间与耗电曲线（不同传感器差异很大）；
//   - Policy/Tier 把电量分档与场景目标频率映射为期望频率，策略可被子类嵌入覆盖；
//   - Governor 在期望频率之上做防抖（候选保持 + 切换冷却 + 临界电量直降）；
//   - Trace/Calibrate 用确定性事件轨迹扫描频率区间，核对区间两端的数据完整性与耗电差；
//   - Simulate 并排跑“固定最高频”与“场景+电量自适应”两版一小时，给出耗电倍数。
//
// 所有能耗数字单位统一为毫焦（mJ），功率为毫瓦（mW = mJ/s）。
package sensor

import (
	"fmt"
	"time"

	"gomobile/internal/model"
)

// DefaultBatteryCapMJ 是参考电池容量：4000mAh × 3.85V = 15.4Wh = 55,440,000 mJ。
// 报告里的“掉电百分比”都按这块电池折算；换成别的机型只需改这个常数。
const DefaultBatteryCapMJ = 55_440_000.0

// Profile 是一个传感器采样链路的画像：频率区间 + 线性耗电曲线。
//
// 耗电模型 P(hz) = BaseMW + SampleMJ * hz：
//   - BaseMW 是与采样率无关的底耗（传感器轨电、采集服务、唤醒锁基线）；
//   - SampleMJ 是每个样本的有效耗电（读取 + 逐样本处理 + 唤醒），
//     数值上也等于“每提升 1Hz 增加的毫瓦数”。
//
// 曲线刻意保持线性、系数显式：它是可标定、可复算的工程模型，
// 不是某颗芯片的 datasheet 实测值；基准链路的系数已按现场观测锚定（见 BenchmarkProfile）。
type Profile struct {
	Name     string  // 传感器/链路名
	MinHz    float64 // 允许的最低频率（临界电量兜底档）
	MaxHz    float64 // 允许的最高频率（现状写死的“最高档”）
	BaseMW   float64 // 频率无关底耗 mW
	SampleMJ float64 // 单样本有效耗电 mJ
}

// Validate 检查画像参数。
func (p Profile) Validate() error {
	if p.Name == "" {
		return fmt.Errorf("%w: profile name 为空", model.ErrBadOption)
	}
	if p.MinHz <= 0 || p.MaxHz <= 0 || p.MinHz > p.MaxHz {
		return fmt.Errorf("%w: %s 频率区间非法 [min=%v max=%v]", model.ErrBadOption, p.Name, p.MinHz, p.MaxHz)
	}
	if p.BaseMW < 0 || p.SampleMJ < 0 {
		return fmt.Errorf("%w: %s 耗电系数不能为负", model.ErrBadOption, p.Name)
	}
	return nil
}

// ClampHz 把请求频率夹到画像区间。
func (p Profile) ClampHz(hz float64) float64 {
	if hz < p.MinHz {
		return p.MinHz
	}
	if hz > p.MaxHz {
		return p.MaxHz
	}
	return hz
}

// PowerMW 返回给定频率下的等效功率 mW。
func (p Profile) PowerMW(hz float64) float64 {
	return p.BaseMW + p.SampleMJ*p.ClampHz(hz)
}

// EnergyMJ 返回以 hz 采样 duration 时长的能耗（mJ）。
func (p Profile) EnergyMJ(hz float64, duration time.Duration) float64 {
	if duration <= 0 {
		return 0
	}
	return p.PowerMW(hz) * duration.Seconds()
}

// DrainPctPerHour 返回该频率连续一小时占参考电池的掉电百分比。
func (p Profile) DrainPctPerHour(hz float64, capMJ float64) float64 {
	if capMJ <= 0 {
		capMJ = DefaultBatteryCapMJ
	}
	return p.EnergyMJ(hz, time.Hour) / capMJ * 100
}

// CalibratedProfile 按现场锚点反解单样本成本：
// 已知 maxHz 下连续一小时掉电 anchorPctPerHour（如现场观测的 30%），
// 且底耗为 baseMW，则 SampleMJ = (P_max - BaseMW) / MaxHz。
// 这样模型的最高频端点与实测锚点严格一致，其余频率由曲线外推。
func CalibratedProfile(name string, minHz, maxHz, baseMW, anchorPctPerHour, capMJ float64) Profile {
	if capMJ <= 0 {
		capMJ = DefaultBatteryCapMJ
	}
	pMaxMW := anchorPctPerHour / 100 * capMJ / 3600 // 一小时能耗 / 3600s = 平均功率 mW
	sample := (pMaxMW - baseMW) / maxHz
	if sample < 0 {
		sample = 0
	}
	return Profile{Name: name, MinHz: minHz, MaxHz: maxHz, BaseMW: baseMW, SampleMJ: sample}
}

// BenchmarkProfile 是本次问题的基准链路：App 内“高频运动采样（加速度计 +
// 逐样本业务处理 + 唤醒）”，现状把频率写死在最高档 100Hz。
//
// 锚点：页面停留一小时、最高频 → 掉电 30%（现场反馈）。
// 底耗取 1700mW（采集服务/传感器轨/唤醒锁的持续开销，不随采样率消失），
// 反解单样本有效成本 ≈ 29.2mJ，最高频等效功率恰为 4620mW。
func BenchmarkProfile() Profile {
	return CalibratedProfile(
		"高频运动采样链路(加速度计+逐样本处理)",
		1, 100, 1700, 30, DefaultBatteryCapMJ,
	)
}

// AccelProfile 是裸加速度计硬件曲线：便宜、区间宽，频率对耗电影响小。
func AccelProfile() Profile {
	return Profile{Name: "加速度计(裸硬件)", MinHz: 1, MaxHz: 200, BaseMW: 4, SampleMJ: 0.015}
}

// GyroProfile 是陀螺仪曲线：MEMS 耗电随率上升明显，底耗更高。
func GyroProfile() Profile {
	return Profile{Name: "陀螺仪", MinHz: 5, MaxHz: 200, BaseMW: 18, SampleMJ: 0.08}
}

// GNSSProfile 是定位曲线：射频固定开销占主导，频率区间只有 0.1~1Hz，
// 每修复一次都有射频/解调成本——和加速度计曲线形状完全不同。
func GNSSProfile() Profile {
	return Profile{Name: "GNSS定位", MinHz: 0.1, MaxHz: 1, BaseMW: 120, SampleMJ: 300}
}

// HRProfile 是光学心率(PPG)曲线：LED 驱动底耗 + 每个采样脉冲成本。
func HRProfile() Profile {
	return Profile{Name: "光学心率PPG", MinHz: 1, MaxHz: 50, BaseMW: 25, SampleMJ: 1.2}
}

// SensorPreset 把一个传感器画像和它专属的分档策略绑在一起。
type SensorPreset struct {
	Profile Profile
	Policy  Policy
}

// PresetSensors 返回四个耗电曲线差异显著的传感器及其默认策略，
// 用于证明“同一套分档框架、不同传感器必须有不同档位/可被子类覆盖”。
func PresetSensors() []SensorPreset {
	bench := BenchmarkProfile()
	return []SensorPreset{
		{Profile: bench, Policy: NewBasePolicy(DefaultTiers(), DefaultSceneHz(), 16)},
		{Profile: AccelProfile(), Policy: NewBasePolicy(DefaultTiers(), DefaultSceneHz(), 16)},
		{Profile: GyroProfile(), Policy: NewBasePolicy(GyroTiers(), GyroSceneHz(), 10)},
		{Profile: GNSSProfile(), Policy: NewGNSSPolicy()}, // 子类覆盖：通用 Hz 档对 GNSS 无意义
		{Profile: HRProfile(), Policy: NewBasePolicy(HRTiers(), HRSceneHz(), 5)},
	}
}
