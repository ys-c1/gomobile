// Package api 是 gomobile 的对外入口。
package api

import (
	"fmt"
	"time"

	"gomobile/internal/bridge"
	"gomobile/internal/lifecycle"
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
	Life       = lifecycle.Guard
	LifeToken  = lifecycle.Token
	LifePhase  = lifecycle.Phase
	LifeReason = lifecycle.Reason
	LifeTask   = lifecycle.TaskInfo
	LifeStats  = lifecycle.Stats
	LifeDrop   = lifecycle.DropRecord
)

// 权限状态常量。
const (
	Unknown    = model.Unknown
	Granted    = model.Granted
	Denied     = model.Denied
	Restricted = model.Restricted
)

// 页面判活阶段与回调丢弃原因。
const (
	LifeActive    = lifecycle.PhaseActive
	LifeDestroyed = lifecycle.PhaseDestroyed

	DropOK        = lifecycle.ReasonOK
	DropDestroyed = lifecycle.ReasonDestroyed
	DropStale     = lifecycle.ReasonStale
	DropUnknown   = lifecycle.ReasonUnknown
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
//
// Life 是页面回调判活器：所有“页面销毁后仍可能完成”的异步回调都应在
// 触达界面前经它判活（见 Destroy/Recreate/LiveCallback）。权限排队回调
// 已在 New 中自动接入判活集合。
type Device struct {
	Opt    Options
	Perms  *Machine
	Bridge *Caller
	Notify *notify.Scheduler
	Loc    *loc.Sampler
	Life   *Life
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
	life := lifecycle.New()
	d := &Device{
		Opt:    opt,
		Perms:  perm.New(),
		Bridge: bridge.New(time.Duration(opt.BridgeTimeoutMS) * time.Millisecond),
		Notify: sch,
		Loc:    smp,
		Life:   life,
	}
	// 权限结果是典型的“页面销毁后仍可能回来”的异步回调：给每条排队唤醒
	// 包一层代次判活，Set 唤醒时若页面已销毁或已重建，回调直接丢弃，
	// 不会更新已回收的界面，也不会补发给新页面。
	d.Perms.SetWaiterWrapper(d.wrapPermWaiter)
	return d, nil
}

// wrapPermWaiter 把 perm 的排队唤醒回调登记进 Life 的必须判活集合，
// 并在唤醒边界做判活。
func (d *Device) wrapPermWaiter(name string, cb func(model.PermState)) func(model.PermState) {
	tok := d.Life.Register("perm:" + name)
	return func(st model.PermState) {
		d.Life.Fire(tok, func() { cb(st) })
	}
}

// Destroy 通知宿主当前页面已销毁（对应 Activity.onDestroy / 视图回收）。
// 此后完成的在途异步回调判活不通过，按 DropDestroyed 丢弃。幂等。
//
// 若宿主采用“每页一个 Device”的形态，销毁后即可弃用整个 Device；
// 若 Device 跨重建复用，则重建时另调 Recreate。
func (d *Device) Destroy() { d.Life.Destroy() }

// Recreate 通知宿主页面已重建（配置变更、进程恢复或重新进入页面）：
// 判活器开启新一代，返回新代次。旧页面遗留回调此后完成时按 DropStale
// 丢弃——重建后的回调应丢弃而不是补发，本接口不提供任何重放。
func (d *Device) Recreate() int64 { return d.Life.Recreate() }

// LiveCallback 登记一个必须判活的异步界面回调，返回任务完成时调用的闭包。
// 闭包触发时自动判活：仅当页面仍属当前存活代才执行 update；
// 页面已销毁或已重建（令牌属于旧代）时 update 不会执行。
// kind 用于判活集合快照与丢弃统计（如 "bridge:vibrate"、"loc:fix"）。
func (d *Device) LiveCallback(kind string, update func()) func() {
	return d.Life.Wrap(kind, update)
}

// FireLive 用预先 Register 得到的令牌结算一个回调，适用于自行管理任务
// 调度（goroutine/原生回包）的场景。返回 update 是否被执行。
func (d *Device) FireLive(tok LifeToken, update func()) bool {
	return d.Life.Fire(tok, update)
}

// MustCheckCount 返回“必须判活的回调集合”的基数，
// 即页面销毁时刻仍可能完成的异步任务数。
func (d *Device) MustCheckCount() int { return d.Life.Outstanding() }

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
