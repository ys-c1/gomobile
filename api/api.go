// Package api 是 gomobile 的对外入口。
package api

import (
	"fmt"
	"time"

	"gomobile/internal/bridge"
	"gomobile/internal/deeplink"
	"gomobile/internal/loc"
	"gomobile/internal/model"
	"gomobile/internal/notify"
	"gomobile/internal/perm"
	"gomobile/internal/thread"
)

// 类型别名。
type (
	PermState = model.PermState
	Fix       = model.Fix
	Item      = notify.Item
	Caller    = bridge.Caller
	Machine   = perm.Machine
	Link      = deeplink.Link
)

// 主线程派发器类型再导出，宿主侧注入平台实现时直接可用。
type (
	Dispatcher = thread.Dispatcher
	MainLoop   = thread.Loop
	MainConfig = thread.Config
	DirectMain = thread.Direct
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
}

// DefaultOptions 返回默认参数。
func DefaultOptions() Options {
	return Options{BridgeTimeoutMS: 800, NotifyPerMin: 4, QuietFrom: 23, QuietTo: 7,
		MinIntervalMS: 1000, MinDistanceM: 10, MinAccuracyM: 50}
}

func (o Options) validate() error {
	if o.BridgeTimeoutMS <= 0 || o.NotifyPerMin <= 0 {
		return fmt.Errorf("%w: timeout=%d perMin=%d", model.ErrBadOption, o.BridgeTimeoutMS, o.NotifyPerMin)
	}
	return nil
}

// Device 把五块能力装在一起。
type Device struct {
	Opt    Options
	Main   Dispatcher
	Perms  *Machine
	Bridge *Caller
	Notify *notify.Scheduler
	Loc    *loc.Sampler
}

// New 建设备壳，不注入主线程派发器：所有回调在调用线程直接执行，
// 仅用于命令行/无界面环境与存量调用。真机请用 NewWithMain。
func New(opt Options) (*Device, error) {
	return NewWithMain(opt, nil)
}

// NewWithMain 建设备壳并绑定主线程派发器。所有触碰界面状态的回调
// （授权放行、桥接回包、通知发出、定位上报、深链跳转）都经 main 派发；
// main 为 nil 时等价于 New。
func NewWithMain(opt Options, main Dispatcher) (*Device, error) {
	if err := opt.validate(); err != nil {
		return nil, err
	}
	if main == nil {
		main = thread.Direct{}
	}
	sch, err := notify.New(opt.NotifyPerMin, opt.QuietFrom, opt.QuietTo, main)
	if err != nil {
		return nil, err
	}
	smp, err := loc.New(opt.MinIntervalMS, opt.MinDistanceM, opt.MinAccuracyM, main)
	if err != nil {
		return nil, err
	}
	return &Device{
		Opt:    opt,
		Main:   main,
		Perms:  perm.New(main),
		Bridge: bridge.New(time.Duration(opt.BridgeTimeoutMS)*time.Millisecond, main),
		Notify: sch,
		Loc:    smp,
	}, nil
}

// RequestPermission 记录一次授权结果；排队中的 waiter 将在主线程执行。
func (d *Device) RequestPermission(name string, st PermState) bool { return d.Perms.Set(name, st) }

// Call 走一次同步桥接：登记、投递回包（由调用方或测试提供）、等待。
// 回包的通道写入仍经主线程派发，本方法阻塞等待结果。
func (d *Device) Call(method string, payload string, reply func(id string) model.Reply) (model.Reply, error) {
	id, ch := d.Bridge.Begin()
	if reply != nil {
		if err := d.Bridge.Deliver(reply(id)); err != nil {
			return model.Reply{ID: id}, err
		}
	}
	return d.Bridge.Wait(id, ch)
}

// CallAsync 走一次异步桥接，适配原生回包落在工作线程的真机场景：
// Begin 后由宿主在任意线程调用 Bridge.Deliver，onDone 保证在主线程执行。
func (d *Device) CallAsync(method string, payload string, onDone func(model.Reply, error)) string {
	id, ch := d.Bridge.Begin()
	go func() {
		r, err := d.Bridge.Wait(id, ch)
		_ = d.Main.Post(func() { onDone(r, err) })
	}()
	return id
}

// Schedule 排一条通知。
func (d *Device) Schedule(title string, now time.Time) error {
	return d.Notify.Enqueue(notify.Item{Title: title, At: now}, now)
}

// Drain 在速率上限内发出通知；onSent 非空时每条在主线程回调。
func (d *Device) Drain(now time.Time, onSent func(Item)) int {
	return d.Notify.Drain(now, onSent)
}

// Feed 喂一个定位点；通过过滤后 onEmit 在主线程被调用，高频点按合并键折叠。
func (d *Device) Feed(f Fix, onEmit func(Fix)) error { return d.Loc.Feed(f, onEmit) }

// OpenLink 解析深链并跳转：纯解析在调用线程完成（不碰界面），
// 只有 navigate 触碰页面状态，派发到主线程执行。
func (d *Device) OpenLink(raw string, navigate func(*Link)) (*Link, error) {
	l, err := deeplink.Parse(raw)
	if err != nil {
		return nil, err
	}
	if err := d.Main.Post(func() { navigate(l) }); err != nil {
		return nil, err
	}
	return l, nil
}
