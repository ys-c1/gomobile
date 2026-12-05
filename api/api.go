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
)

// 类型别名。
type (
	PermState = model.PermState
	Fix       = model.Fix
	Item      = notify.Item
	Caller    = bridge.Caller
	Machine   = perm.Machine
	Segment   = bridge.Segment
	Window    = bridge.Window
)

// 错误常量。
var ErrExhausted = model.ErrExhausted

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
	BridgeCapacity  int     // 请求号段容量，默认 1024；0 表示不设上限、号永不回收
	BridgeWindowMS  int64   // 请求号回收窗口毫秒，默认 200；仅定长号段生效
	NotifyPerMin    int     // 每分钟通知上限，默认 4
	QuietFrom       int     // 免打扰起始小时，默认 23
	QuietTo         int     // 免打扰结束小时，默认 7
	MinIntervalMS   int64   // 定位最小上报间隔，默认 1000
	MinDistanceM    float64 // 定位最小位移，默认 10
	MinAccuracyM    float64 // 允许的最差精度，默认 50
}

// DefaultOptions 返回默认参数。
func DefaultOptions() Options {
	return Options{BridgeTimeoutMS: 800, BridgeCapacity: 1024, BridgeWindowMS: 200,
		NotifyPerMin: 4, QuietFrom: 23, QuietTo: 7,
		MinIntervalMS: 1000, MinDistanceM: 10, MinAccuracyM: 50}
}

func (o Options) validate() error {
	if o.BridgeTimeoutMS <= 0 || o.NotifyPerMin <= 0 {
		return fmt.Errorf("%w: timeout=%d perMin=%d", model.ErrBadOption, o.BridgeTimeoutMS, o.NotifyPerMin)
	}
	if o.BridgeCapacity < 0 || o.BridgeWindowMS < 0 {
		return fmt.Errorf("%w: capacity=%d windowMS=%d", model.ErrBadOption, o.BridgeCapacity, o.BridgeWindowMS)
	}
	return nil
}

// Device 把四块能力装在一起。
type Device struct {
	Opt    Options
	Perms  *Machine
	Bridge *Caller
	Notify *notify.Scheduler
	Loc    *loc.Sampler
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
	return &Device{Opt: opt, Perms: perm.New(),
		Bridge: bridge.NewBounded(time.Duration(opt.BridgeTimeoutMS)*time.Millisecond,
			opt.BridgeCapacity, time.Duration(opt.BridgeWindowMS)*time.Millisecond),
		Notify: sch, Loc: smp}, nil
}

// RequestPermission 记录一次授权结果。
func (d *Device) RequestPermission(name string, st PermState) bool { return d.Perms.Set(name, st) }

// Call 走一次桥接：登记、投递回包（由调用方或测试提供）、等待。
// 号段耗尽时直接返回 ErrExhausted，不等待超时。
func (d *Device) Call(method string, payload string, reply func(id string) model.Reply) (model.Reply, error) {
	id, ch, err := d.Bridge.BeginE()
	if err != nil {
		return model.Reply{}, err
	}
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
