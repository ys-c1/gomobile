// Package api 是 gomobile 的对外入口。
package api

import (
	"fmt"
	"time"

	"gomobile/internal/bridge"
	"gomobile/internal/loc"
	"gomobile/internal/model"
	"gomobile/internal/notify"
	"gomobile/internal/perm"
	"gomobile/internal/sensor"
)

// 类型别名。
type (
	PermState   = model.PermState
	Fix         = model.Fix
	Item        = notify.Item
	Caller      = bridge.Caller
	Machine     = perm.Machine
	SensorScene = sensor.Scene
	SensorDec   = sensor.Decision
)

// 传感器场景常量（转发 internal/sensor，供外部入口使用）。
const (
	SensorSceneUnknown     = sensor.SceneUnknown
	SensorScenePageStay    = sensor.ScenePageStay
	SensorSceneInteraction = sensor.SceneInteraction
	SensorSceneWalking     = sensor.SceneWalking
	SensorSceneRunning     = sensor.SceneRunning
	SensorSceneDriving     = sensor.SceneDriving
)

// 权限状态常量。
const (
	Unknown    = model.Unknown
	Granted    = model.Granted
	Denied     = model.Denied
	Restricted = model.Restricted
)

// Options 是所有可调参数的唯一入口。
type Options struct {
	BridgeTimeoutMS int     // 桥接超时毫秒，默认 800
	NotifyPerMin    int     // 每分钟通知上限，默认 4
	QuietFrom       int     // 免打扰起始小时，默认 23
	QuietTo         int     // 免打扰结束小时，默认 7
	MinIntervalMS   int64   // 定位最小上报间隔，默认 1000
	MinDistanceM    float64 // 定位最小位移，默认 10
	MinAccuracyM    float64 // 允许的最差精度，默认 50

	// 传感器采样频率治理的防抖参数（毫秒），默认见 DefaultOptions。
	SensorDebounceUpMS   int // 升频候选保持时长，默认 4000
	SensorDebounceDownMS int // 降频候选保持时长，默认 2000
	SensorCooldownMS     int // 两次频率切换最小间隔，默认 5000
}

// DefaultOptions 返回默认参数。
func DefaultOptions() Options {
	return Options{BridgeTimeoutMS: 800, NotifyPerMin: 4, QuietFrom: 23, QuietTo: 7,
		MinIntervalMS: 1000, MinDistanceM: 10, MinAccuracyM: 50,
		SensorDebounceUpMS: 4000, SensorDebounceDownMS: 2000, SensorCooldownMS: 5000}
}

func (o Options) validate() error {
	if o.BridgeTimeoutMS <= 0 || o.NotifyPerMin <= 0 {
		return fmt.Errorf("%w: timeout=%d perMin=%d", model.ErrBadOption, o.BridgeTimeoutMS, o.NotifyPerMin)
	}
	if o.SensorDebounceUpMS < 0 || o.SensorDebounceDownMS < 0 || o.SensorCooldownMS < 0 {
		return fmt.Errorf("%w: sensor debounce/cooldown 不能为负", model.ErrBadOption)
	}
	return nil
}

// Device 把五块能力装在一起。
type Device struct {
	Opt    Options
	Perms  *Machine
	Bridge *Caller
	Notify *notify.Scheduler
	Loc    *loc.Sampler
	Sensor *sensor.Governor
}

// New 建设备壳。
func New(opt Options) (*Device, error) {
	if err := opt.validate(); err != nil {
		return nil, err
	}
	sch, err := notify.New(opt.NotifyPerMin, opt.QuietFrom, opt.QuietTo)
	if err != nil {
		return nil, err
	}
	smp, err := loc.New(opt.MinIntervalMS, opt.MinDistanceM, opt.MinAccuracyM)
	if err != nil {
		return nil, err
	}
	scfg := sensor.DefaultGovernorConfig()
	scfg.DebounceUp = time.Duration(opt.SensorDebounceUpMS) * time.Millisecond
	scfg.DebounceDown = time.Duration(opt.SensorDebounceDownMS) * time.Millisecond
	scfg.Cooldown = time.Duration(opt.SensorCooldownMS) * time.Millisecond
	sgov, err := sensor.NewGovernor(scfg)
	if err != nil {
		return nil, err
	}
	return &Device{Opt: opt, Perms: perm.New(),
		Bridge: bridge.New(time.Duration(opt.BridgeTimeoutMS) * time.Millisecond),
		Notify: sch, Loc: smp, Sensor: sgov}, nil
}

// RequestPermission 记录一次授权结果。
func (d *Device) RequestPermission(name string, st PermState) bool { return d.Perms.Set(name, st) }

// Call 走一次桥接：登记、投递回包（由调用方或测试提供）、等待。
func (d *Device) Call(method string, payload string, reply func(id string) model.Reply) (model.Reply, error) {
	id, ch := d.Bridge.Begin()
	if reply != nil {
		d.Bridge.Deliver(reply(id))
	}
	return d.Bridge.Wait(id, ch)
}

// Schedule 排一条通知。
func (d *Device) Schedule(title string, now time.Time) error {
	return d.Notify.Enqueue(notify.Item{Title: title, At: now}, now)
}

// Feed 喂一个定位点。
func (d *Device) Feed(f Fix) (bool, string) { return d.Loc.ShouldEmit(f) }

// UpdateSensor 喂入当前时间、电量百分比与场景，返回防抖+分档+量化后的采样频率决策。
// 实际频率由调用方下发给原生传感器（也可在 sensor.Config.Sink 里挂回调）。
func (d *Device) UpdateSensor(now time.Time, batteryPct float64, scene SensorScene) SensorDec {
	return d.Sensor.Update(now, batteryPct, scene)
}
