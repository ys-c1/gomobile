// Package api 是 gomobile 的对外入口。
package api

import (
	"fmt"
	"time"

	"gomobile/internal/bridge"
	"gomobile/internal/caps"
	"gomobile/internal/loc"
	"gomobile/internal/model"
	"gomobile/internal/notify"
	"gomobile/internal/perm"
)

// 类型别名。
type (
	PermState  = model.PermState
	Fix        = model.Fix
	Item       = notify.Item
	Caller     = bridge.Caller
	Machine    = perm.Machine
	Negotiator = caps.Negotiator
	Snapshot   = caps.Snapshot
)

// FallbackFunc 是能力位不支持时的本地降级。返回降级回包；返回错误则向上抛 ErrUnsupported。
type FallbackFunc func(method, payload string) (model.Reply, error)

// 权限状态常量。
const (
	Unknown    = model.Unknown
	Granted    = model.Granted
	Denied     = model.Denied
	Restricted = model.Restricted
)

// Options 是所有可调参数的唯一入口。
type Options struct {
	BridgeTimeoutMS int           // 桥接超时毫秒，默认 800
	NotifyPerMin    int           // 每分钟通知上限，默认 4
	QuietFrom       int           // 免打扰起始小时，默认 23
	QuietTo         int           // 免打扰结束小时，默认 7
	MinIntervalMS   int64         // 定位最小上报间隔，默认 1000
	MinDistanceM    float64       // 定位最小位移，默认 10
	MinAccuracyM    float64       // 允许的最差精度，默认 50
	CapTTL          time.Duration // 能力位缓存有效期，默认 24h；0 表示只靠版本/事件作废
}

// DefaultOptions 返回默认参数。
func DefaultOptions() Options {
	return Options{BridgeTimeoutMS: 800, NotifyPerMin: 4, QuietFrom: 23, QuietTo: 7,
		MinIntervalMS: 1000, MinDistanceM: 10, MinAccuracyM: 50, CapTTL: 24 * time.Hour}
}

func (o Options) validate() error {
	if o.BridgeTimeoutMS <= 0 || o.NotifyPerMin <= 0 {
		return fmt.Errorf("%w: timeout=%d perMin=%d", model.ErrBadOption, o.BridgeTimeoutMS, o.NotifyPerMin)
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
	Caps   *Negotiator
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
	// 未挂探针时协商器返回空能力位：所有可协商方法直接走降级，默认安全、永不白屏。
	return &Device{Opt: opt, Perms: perm.New(),
		Bridge: bridge.New(time.Duration(opt.BridgeTimeoutMS) * time.Millisecond),
		Notify: sch, Loc: smp, Caps: caps.New(nil, caps.Options{TTL: opt.CapTTL})}, nil
}

// AttachCaps 挂上原生能力探针；version 可为 nil。挂接即作废旧缓存，保证首批调用重新探测。
func (d *Device) AttachCaps(probe caps.ProbeFunc, version caps.VersionFunc) {
	d.Caps = caps.New(probe, caps.Options{TTL: d.Opt.CapTTL}).WithVersion(version)
}

// Negotiate 查能力位：该方法当前原生层能不能直接调。
// 免协商方法直接放行；其余方法命中缓存即返回，未命中触发一次合并探测。
func (d *Device) Negotiate(method string) bool { return d.Caps.Supported(method) }

// RequestPermission 记录一次授权结果。
func (d *Device) RequestPermission(name string, st PermState) bool { return d.Perms.Set(name, st) }

// Call 走一次桥接：登记、投递回包（由调用方或测试提供）、等待。
// 注意：不做能力协商，仅适合已知基线方法；新方法请用 CallGuarded。
func (d *Device) Call(method string, payload string, reply func(id string) model.Reply) (model.Reply, error) {
	id, ch := d.Bridge.Begin()
	if reply != nil {
		d.Bridge.Deliver(reply(id))
	}
	return d.Bridge.Wait(id, ch)
}

// CallGuarded 是带能力协商的调用：
// 先查能力位（命中缓存无桥接开销），不支持且给了 fallback 就本地降级，
// 没有 fallback 直接返回 ErrUnsupported——不向老原生层发起它不认识的调用，因此不会白屏。
func (d *Device) CallGuarded(method, payload string, reply func(id string) model.Reply, fallback FallbackFunc) (model.Reply, error) {
	if d.Caps.Supported(method) {
		return d.Call(method, payload, reply)
	}
	if fallback != nil {
		r, err := fallback(method, payload)
		if err != nil {
			return model.Reply{}, fmt.Errorf("%w: %s: %v", model.ErrUnsupported, method, err)
		}
		return r, nil
	}
	return model.Reply{}, fmt.Errorf("%w: %s", model.ErrUnsupported, method)
}

// Schedule 排一条通知。
func (d *Device) Schedule(title string, now time.Time) error {
	return d.Notify.Enqueue(notify.Item{Title: title, At: now}, now)
}

// Feed 喂一个定位点。
func (d *Device) Feed(f Fix) (bool, string) { return d.Loc.ShouldEmit(f) }
