package sensor

// Scene 是采样时所处的使用场景。场景决定“数据完整性需要多高的频率”，
// 电量档位决定“允许把频率压到多低”，两者在 Policy.Plan 里取交集。
type Scene string

const (
	// SceneUnknown 未知场景：按保守默认频率处理。
	SceneUnknown Scene = "unknown"
	// ScenePageStay 页面停留/静止浏览：设备基本静止，只有稀疏的滑动/倾斜瞬态。
	ScenePageStay Scene = "page-stay"
	// SceneInteraction 活跃交互：连续滑动、拖拽、倾斜等短时高动态。
	SceneInteraction Scene = "interaction"
	// SceneWalking 步行：约 1~2Hz 步态 + 谐波，需要中等频率。
	SceneWalking Scene = "walking"
	// SceneRunning 跑步：约 3Hz 步频 + 高频冲击，需要高频率。
	SceneRunning Scene = "running"
	// SceneDriving 行车：运动平滑但持续，中等频率即可。
	SceneDriving Scene = "driving"
)

// String 返回中文场景名，用于报告与日志。
func (s Scene) String() string {
	switch s {
	case ScenePageStay:
		return "页面停留"
	case SceneInteraction:
		return "活跃交互"
	case SceneWalking:
		return "步行"
	case SceneRunning:
		return "跑步"
	case SceneDriving:
		return "行车"
	case SceneUnknown:
		return "未知"
	}
	return string(s)
}

// DefaultSceneHz 是基准运动链路在各场景下的目标频率（Hz）。
//
// 页面停留 20Hz 不是拍脑袋：calibrate.go 的确定性扫描显示，
// 该场景地面真值事件在 20Hz 首次达到 95% 完整率（见报告区间表）；
// 活跃交互取完整率饱和点 50Hz；其余场景按信号带宽经验取值。
func DefaultSceneHz() map[Scene]float64 {
	return map[Scene]float64{
		ScenePageStay:    20,
		SceneInteraction: 50,
		SceneWalking:     25,
		SceneRunning:     50,
		SceneDriving:     20,
		SceneUnknown:     16,
	}
}

// GyroSceneHz 陀螺仪场景目标：陀螺仪信号带宽更高，整体上一档。
func GyroSceneHz() map[Scene]float64 {
	return map[Scene]float64{
		ScenePageStay:    16,
		SceneInteraction: 100,
		SceneWalking:     50,
		SceneRunning:     100,
		SceneDriving:     25,
		SceneUnknown:     20,
	}
}

// HRSceneHz 心率场景目标：PPG 有效脉搏带宽低，日常 5~10Hz 足够。
func HRSceneHz() map[Scene]float64 {
	return map[Scene]float64{
		ScenePageStay:    5,
		SceneInteraction: 25,
		SceneWalking:     10,
		SceneRunning:     25,
		SceneDriving:     5,
		SceneUnknown:     5,
	}
}
