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
	"gomobile/internal/telemetry"
)

// 类型别名。
type (
	PermState = model.PermState
	Fix       = model.Fix
	Item      = notify.Item
	Caller    = bridge.Caller
	Machine   = perm.Machine
	Recorder  = telemetry.Recorder
	Stage     = telemetry.Stage
	Event     = telemetry.Event
	Report    = telemetry.Report
)

// 埋点环节常量。
const (
	StageEnqueued   = telemetry.Enqueued
	StageDispatched = telemetry.Dispatched
	StageDelivered  = telemetry.Delivered
	StageClicked    = telemetry.Clicked
	StageFailed     = telemetry.Failed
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

// Device 把四块能力装在一起。
type Device struct {
	Opt    Options
	Perms  *Machine
	Bridge *Caller
	Notify *notify.Scheduler
	Loc    *loc.Sampler
	Tel    *Recorder // 送达链路异步埋点，未挂时为 nil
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
		Bridge: bridge.New(time.Duration(opt.BridgeTimeoutMS) * time.Millisecond),
		Notify: sch, Loc: smp}, nil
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

// Schedule 排一条通知。ID 为空时自动生成消息号。
func (d *Device) Schedule(title string, now time.Time) error {
	return d.Notify.Enqueue(notify.Item{Title: title, At: now}, now)
}

// ScheduleMsg 用指定消息号排一条通知；同一消息号不可重复入队。
func (d *Device) ScheduleMsg(id, title string, now time.Time) error {
	return d.Notify.Enqueue(notify.Item{ID: id, Title: title, At: now}, now)
}

// RetryNotification 用原消息号重试，尝试序号自动递增，不会记成第二条。
func (d *Device) RetryNotification(id, title string, now time.Time) error {
	return d.Notify.Retry(notify.Item{ID: id, Title: title, At: now}, now)
}

// DrainNotifications 在速率上限内发送，返回实际发出的通知（含消息号与尝试序号）。
func (d *Device) DrainNotifications(now time.Time) []notify.Sent { return d.Notify.Drain(now) }

// MarkDelivered 回填设备侧到达确认，消息号必须是发送时的那一个。
func (d *Device) MarkDelivered(id string, now time.Time) { d.Notify.MarkDelivered(id, now) }

// MarkClicked 回填点击，深链落地页要把消息号透传回来。
func (d *Device) MarkClicked(id string, now time.Time) { d.Notify.MarkClicked(id, now) }

// MarkFailed 回填一次发送失败；重试用 RetryNotification 并沿用同一消息号。
func (d *Device) MarkFailed(id string, now time.Time) { d.Notify.MarkFailed(id, now) }

// DeliveryReport 返回送达链路的聚合快照；未挂埋点器时为空报表。
func (d *Device) DeliveryReport() telemetry.Report {
	if d.Tel == nil {
		return telemetry.Report{}
	}
	return d.Tel.Snapshot()
}

// Feed 喂一个定位点。
func (d *Device) Feed(f Fix) (bool, string) { return d.Loc.ShouldEmit(f) }
