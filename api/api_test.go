package api

import (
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

func TestSensorGovernorWiring(t *testing.T) {
	d := newDev(t)
	if d.Sensor == nil {
		t.Fatal("Device 应挂载 Sensor Governor")
	}
	t0 := time.Unix(1700000000, 0)
	dec := d.UpdateSensor(t0, 100, SensorScenePageStay)
	if dec.AppliedHz != 20 || !dec.Changed {
		t.Fatalf("启动应直接落到页面停留档 20Hz，实为 %.2f changed=%v", dec.AppliedHz, dec.Changed)
	}
	// 电量跌到临界：绕过防抖立即降到最低 1Hz。
	dec = d.UpdateSensor(t0.Add(100*time.Millisecond), 5, SensorScenePageStay)
	if !dec.Changed || dec.AppliedHz != 1 || dec.Reason != "critical-battery" {
		t.Fatalf("临界电量应直降 1Hz，实为 hz=%.2f changed=%v reason=%s", dec.AppliedHz, dec.Changed, dec.Reason)
	}
}
