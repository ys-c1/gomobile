package api

import (
	"errors"
	"testing"
	"time"

	"gomobile/internal/model"
)

func newDev(t *testing.T) *Device {
	t.Helper()
	d, err := New(DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestPermQueueThenGrant(t *testing.T) {
	d := newDev(t)
	ran := 0
	if now, _ := d.Perms.Do("mic", func() error { ran++; return nil }); now {
		t.Fatal("未知状态下不应立即执行")
	}
	if d.Perms.Pending("mic") != 1 {
		t.Fatalf("应有一条排队，实为 %d", d.Perms.Pending("mic"))
	}
	d.RequestPermission("mic", Granted)
	if ran != 1 {
		t.Fatalf("授权后应执行一次，实为 %d", ran)
	}
}

func TestBridgeTimeout(t *testing.T) {
	d := newDev(t)
	d.Opt.BridgeTimeoutMS = 10
	d.Bridge = NewCallerForTest(10 * time.Millisecond)
	if _, err := d.Call("no-reply", "", nil); err == nil {
		t.Fatal("无回包应超时")
	}
}

func TestNotifyQuietAndCap(t *testing.T) {
	d := newDev(t)
	quiet := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)
	if err := d.Schedule("x", quiet); err == nil {
		t.Fatal("免打扰时段应被拒")
	}
	day := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 10; i++ {
		_ = d.Schedule("y", day)
	}
	if got := d.Notify.Drain(day); got != d.Opt.NotifyPerMin {
		t.Fatalf("每分钟上限应为 %d，实为 %d", d.Opt.NotifyPerMin, got)
	}
}

func TestQuietPierce(t *testing.T) {
	d := newDev(t)
	night := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)
	if err := d.Schedule("tip", night); err == nil {
		t.Fatal("普通通知静默时段应被拦")
	}
	if err := d.ScheduleLevel("disk-full", "磁盘将满", Critical, night); err != nil {
		t.Fatalf("白名单关键事件应穿透：%v", err)
	}
	if left := d.Notify.PierceLeft(night); left != d.Opt.PiercePerNight-1 {
		t.Fatalf("穿透后剩余应为 %d，实为 %d", d.Opt.PiercePerNight-1, left)
	}
	if err := d.ScheduleLevel("marketing", "促销", Critical, night); err == nil {
		t.Fatal("非白名单事件不应穿透")
	}
	for i := 0; i < d.Opt.PiercePerNight-1; i++ {
		if err := d.ScheduleLevel("security-alert", "入侵告警", Critical, night); err != nil {
			t.Fatalf("上限内应穿透：%v", err)
		}
	}
	if err := d.ScheduleLevel("bridge-down", "桥接断开", Critical, night); !errors.Is(err, model.ErrPierceCap) {
		t.Fatalf("超限应报 ErrPierceCap，实为 %v", err)
	}
	audit := d.NotifyAudit()
	if len(audit) != 6 {
		t.Fatalf("每次裁决都应有审计，实为 %d 条", len(audit))
	}
	if !audit[1].Allowed || audit[1].Kind != "disk-full" || audit[1].Reason != "白名单放行" {
		t.Fatalf("审计应能查出是谁放的：%+v", audit[1])
	}
	if last := audit[5]; last.Allowed || last.Reason != "当夜穿透次数用完" || last.Left != 0 {
		t.Fatalf("超限裁决应记原因与剩余次数：%+v", last)
	}
	// 跨夜重置：第二天夜里恢复满额
	nextNight := night.AddDate(0, 0, 1)
	if err := d.ScheduleLevel("disk-full", "磁盘将满", Critical, nextNight); err != nil {
		t.Fatalf("跨夜后穿透计数应重置：%v", err)
	}
}

// TestQuietNightStats 摊开全静默与分级放行两版，核对夜间打扰次数与关键通知延迟。
func TestQuietNightStats(t *testing.T) {
	const total, critical = 25, 6 // 关键事件占 24%
	run := func(pierceCap int) (disturb, delayedCrit int) {
		opt := DefaultOptions()
		opt.PiercePerNight = pierceCap
		d, err := New(opt)
		if err != nil {
			t.Fatal(err)
		}
		base := time.Date(2026, 12, 1, 23, 0, 0, 0, time.UTC)
		for i := 0; i < total; i++ {
			at := base.Add(time.Duration(i) * 20 * time.Minute)
			if i < critical {
				if err := d.ScheduleLevel("disk-full", "磁盘将满", Critical, at); err == nil {
					disturb++ // 当夜立即送达的打扰
				}
			} else {
				_ = d.Schedule("普通", at)
			}
		}
		return disturb, critical - disturb
	}
	fullDisturb, fullDelayed := run(0)
	if fullDisturb != 0 || fullDelayed != critical {
		t.Fatalf("全静默：打扰应为 0、关键延迟应为 %d，实为 %d/%d", critical, fullDisturb, fullDelayed)
	}
	if share := float64(fullDelayed) / total; share < 0.24 || share > 0.25 {
		t.Fatalf("全静默关键延迟占比应为两成四，实为 %.2f", share)
	}
	gradedDisturb, gradedDelayed := run(3)
	if gradedDisturb != 3 || gradedDelayed != 3 {
		t.Fatalf("分级放行：打扰应为 3、关键延迟应为 3，实为 %d/%d", gradedDisturb, gradedDelayed)
	}
	if gradedDisturb >= critical {
		t.Fatal("穿透上限必须压住打扰次数，不能让关键事件占满整夜")
	}
}

func TestLocFilters(t *testing.T) {
	d := newDev(t)
	if ok, _ := d.Feed(Fix{Lat: 31, Lon: 121, AccuracyM: 10, AtMS: 0}); !ok {
		t.Fatal("首个点应上报")
	}
	if ok, why := d.Feed(Fix{Lat: 31, Lon: 121, AccuracyM: 10, AtMS: 100}); ok || why != "interval" {
		t.Fatalf("间隔不足应被拦：ok=%v why=%s", ok, why)
	}
	if ok, why := d.Feed(Fix{Lat: 31.000001, Lon: 121, AccuracyM: 10, AtMS: 5000}); ok || why != "distance" {
		t.Fatalf("位移不足应被拦：ok=%v why=%s", ok, why)
	}
	_ = model.ErrBadOption
}
