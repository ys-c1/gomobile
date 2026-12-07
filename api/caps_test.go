package api

import (
	"errors"
	"sort"
	"testing"
	"time"

	"gomobile/internal/caps"
	"gomobile/internal/deeplink"
	"gomobile/internal/model"
	"gomobile/internal/offline"
)

// fakeNative 模拟一代原生层：只认自己代次目录里的方法。
// 不认识的方法一律不回包（真实老原生的表现：桥接挂死直到超时 → 页面白屏）。
type fakeNative struct {
	gen      int
	version  string
	supports map[string]bool
	latency  time.Duration
}

func newFakeNative(gen int, latency time.Duration) *fakeNative {
	var ver string
	sup := map[string]bool{}
	for _, e := range caps.Catalog() {
		if e.Gen <= gen {
			sup[e.Method] = true
		}
	}
	if gen == 1 {
		ver = "native/1.4.0"
	} else {
		ver = "native/2.1.0"
	}
	return &fakeNative{gen: gen, version: ver, supports: sup, latency: latency}
}

func (f *fakeNative) probe() (caps.Snapshot, error) {
	time.Sleep(f.latency)
	return caps.Snapshot{NativeVersion: f.version, Supported: f.supports, At: time.Now()}, nil
}

func (f *fakeNative) versionFunc() string { return f.version }

// reply 模拟原生回包：认识就回 ok，不认识就静默（不 Deliver，逼出超时白屏）。
func (f *fakeNative) reply(method string) func(id string) model.Reply {
	return func(id string) model.Reply {
		if !f.supports[method] {
			return model.Reply{} // 丢弃，调用方拿不到任何回包
		}
		return model.Reply{ID: id, Payload: "ok:" + method}
	}
}

// localFallback 是已落地的纯 Go 降级路径（deeplink/offline），其余 Gen2 方法给占位降级。
func localFallback(method, payload string) (model.Reply, error) {
	switch method {
	case "deeplink.parse":
		l, err := deeplink.Parse(payload)
		if err != nil {
			return model.Reply{}, err
		}
		return model.Reply{Payload: "fallback:" + l.Fallback}, nil
	case "offline.enqueue":
		q := offline.New()
		if !q.Push(offline.Op{ID: "o1", Kind: "u", Payload: payload}) {
			return model.Reply{}, errors.New("入队失败")
		}
		return model.Reply{Payload: "queued:1"}, nil
	default:
		// 审计/图谱/SSR/数据版本/回填：占位降级，保证不白屏。
		return model.Reply{Payload: "degraded:" + method}, nil
	}
}

var gen2Methods = func() []string {
	var out []string
	for _, e := range caps.Catalog() {
		if e.Negotiate {
			out = append(out, e.Method)
		}
	}
	sort.Strings(out)
	return out
}()

// 流量模型：1000 次调用 = 400 次落在 Gen1 原生 + 600 次落在 Gen2 原生；
// 每台设备的流量里 55% 是 Gen2 新方法、45% 是 Gen1 基线。
// 不协商时白屏 = 400*0.55 = 220 次，占比 22.0%。
const totalCalls = 1000

func buildDevices(t *testing.T, timeoutMS int, withCaps bool) (gen1, gen2 *Device, natives [2]*fakeNative) {
	t.Helper()
	opt := DefaultOptions()
	opt.BridgeTimeoutMS = timeoutMS
	gen1, err := New(opt)
	if err != nil {
		t.Fatal(err)
	}
	gen2, err = New(opt)
	if err != nil {
		t.Fatal(err)
	}
	n1 := newFakeNative(1, time.Millisecond)
	n2 := newFakeNative(2, time.Millisecond)
	if withCaps {
		gen1.AttachCaps(n1.probe, n1.versionFunc)
		gen2.AttachCaps(n2.probe, n2.versionFunc)
	}
	return gen1, gen2, [2]*fakeNative{n1, n2}
}

func methodAt(i int) string {
	if i%100 < 55 {
		return gen2Methods[i%len(gen2Methods)]
	}
	return []string{"vibrate", "perm.request", "notify.schedule", "loc.report"}[i%4]
}

// TestWithoutNegotiationReproducesWhiteScreens 复现现状：无条件调用 → 22% 白屏，且每次白屏吃满超时。
func TestWithoutNegotiationReproducesWhiteScreens(t *testing.T) {
	gen1, gen2, _ := buildDevices(t, 5, false)
	white, succeeded := 0, 0
	start := time.Now()
	for i := 0; i < totalCalls; i++ {
		method := methodAt(i)
		var dev *Device
		var native *fakeNative
		if i < 400 {
			dev, native = gen1, newFakeNative(1, 0)
		} else {
			dev, native = gen2, newFakeNative(2, 0)
		}
		_, err := dev.Call(method, "app://shop/item?id=1", native.reply(method))
		if err != nil {
			if !errors.Is(err, model.ErrTimeout) {
				t.Fatalf("白屏应表现为桥接超时，实为 %v", err)
			}
			white++
		} else {
			succeeded++
		}
	}
	elapsed := time.Since(start)

	if white != 220 {
		t.Fatalf("不协商白屏应为 220 次（22.0%%），实为 %d 次（%.1f%%）", white, 100*float64(white)/totalCalls)
	}
	if succeeded != totalCalls-white {
		t.Fatalf("其余 %d 次调用应全部成功", totalCalls-white)
	}
	t.Logf("【不协商】白屏 %d/%d = %.1f%%，总耗时 %s（每次白屏吃满 5ms 超时）",
		white, totalCalls, 100*float64(white)/totalCalls, elapsed)
}

// TestWithNegotiationZeroWhiteScreens 协商版：白屏归零，不支持即走本地降级，并量化降级耗时。
func TestWithNegotiationZeroWhiteScreens(t *testing.T) {
	gen1, gen2, natives := buildDevices(t, 5, true)
	white, degraded, nativeOK := 0, 0, 0
	var degradeCosts []time.Duration

	for i := 0; i < totalCalls; i++ {
		method := methodAt(i)
		var dev *Device
		var native *fakeNative
		if i < 400 {
			dev, native = gen1, natives[0]
		} else {
			dev, native = gen2, natives[1]
		}
		start := time.Now()
		_, err := dev.CallGuarded(method, "app://shop/item?id=1", native.reply(method), localFallback)
		cost := time.Since(start)
		switch {
		case err != nil:
			white++
		case caps.IsLegacy(method) || native.supports[method]:
			nativeOK++
		default:
			degraded++
			degradeCosts = append(degradeCosts, cost)
		}
	}

	if white != 0 {
		t.Fatalf("协商后白屏必须为 0，实为 %d", white)
	}
	if degraded != 220 {
		t.Fatalf("应触发 220 次本地降级（与不协商的 220 次白屏一一对应），实为 %d", degraded)
	}
	if nativeOK != totalCalls-220 {
		t.Fatalf("原生直连成功应为 %d 次，实为 %d", totalCalls-220, nativeOK)
	}

	sort.Slice(degradeCosts, func(i, j int) bool { return degradeCosts[i] < degradeCosts[j] })
	p50 := degradeCosts[len(degradeCosts)/2]
	p99 := degradeCosts[len(degradeCosts)*99/100]
	max := degradeCosts[len(degradeCosts)-1]
	// 每台设备全流程只允许探测一次（能力位缓存）。
	if gen1.Caps.ProbeCount() != 1 || gen2.Caps.ProbeCount() != 1 {
		t.Fatalf("能力位必须缓存：两台设备各只探测 1 次，实为 %d/%d",
			gen1.Caps.ProbeCount(), gen2.Caps.ProbeCount())
	}
	if p99 > 2*time.Millisecond {
		t.Fatalf("降级 p99 应在亚毫秒~2ms 内（无桥接往返），实为 %s", p99)
	}
	t.Logf("【协商】白屏 0，原生直连 %d，本地降级 %d；降级耗时 p50=%s p99=%s max=%s；探测次数 gen1=%d gen2=%d",
		nativeOK, degraded, p50, p99, max, gen1.Caps.ProbeCount(), gen2.Caps.ProbeCount())
}

// TestDegradationCoversBothGenerations 降级路径必须对新旧两代原生都可用，不能只在最新版上验证。
func TestDegradationCoversBothGenerations(t *testing.T) {
	for _, gen := range []int{1, 2} {
		opt := DefaultOptions()
		opt.BridgeTimeoutMS = 5
		dev, err := New(opt)
		if err != nil {
			t.Fatal(err)
		}
		native := newFakeNative(gen, time.Millisecond)
		dev.AttachCaps(native.probe, native.versionFunc)

		for _, method := range gen2Methods {
			// 两代设备上：不支持就必须能降级，支持就直连——任何一代都不许返回错误/白屏。
			rep, err := dev.CallGuarded(method, "app://shop/item?id=42", native.reply(method), localFallback)
			if err != nil {
				t.Fatalf("Gen%d 上 %s 不应失败: %v", gen, method, err)
			}
			if !native.supports[method] && rep.Payload == "" {
				t.Fatalf("Gen%d 上 %s 降级回包为空", gen, method)
			}
		}
	}
}

// TestHotUpgradeRefreshesCaps 原生热升级后缓存随版本更新，无需重启进程。
func TestHotUpgradeRefreshesCaps(t *testing.T) {
	dev, _, _ := buildDevices(t, 5, false)
	n1 := newFakeNative(1, time.Millisecond)
	var current *fakeNative
	dev.AttachCaps(func() (caps.Snapshot, error) { return current.probe() }, func() string { return current.versionFunc() })

	current = n1
	if dev.Negotiate("ssr.render") {
		t.Fatal("Gen1 原生不应支持 ssr.render")
	}
	current = newFakeNative(2, time.Millisecond) // 进程内热升级
	if !dev.Negotiate("ssr.render") {
		t.Fatal("版本变化后能力位必须更新，ssr.render 应变为可用")
	}
	if dev.Caps.CachedVersion() != "native/2.1.0" {
		t.Fatalf("缓存版本未更新: %q", dev.Caps.CachedVersion())
	}
}

// TestNoFallbackReturnsSentinel 没有降级路径时返回可识别的 ErrUnsupported，而不是发起盲调。
func TestNoFallbackReturnsSentinel(t *testing.T) {
	gen1, _, natives := buildDevices(t, 5, true)
	_, err := gen1.CallGuarded("ssr.render", "", natives[0].reply("ssr.render"), nil)
	if !errors.Is(err, model.ErrUnsupported) {
		t.Fatalf("应返回 ErrUnsupported，实为 %v", err)
	}
	if gen1.Bridge.Inflight() != 0 {
		t.Fatal("不支持的方法根本不应登记在途请求")
	}
}

// TestGuardLatencyVsBridgeTimeout 直观看守路径的成本：缓存命中后协商本身是纳秒级，不拖首帧。
func TestGuardLatencyVsBridgeTimeout(t *testing.T) {
	gen2, _, natives := buildDevices(t, 800, true)
	_ = gen2.Negotiate("deeplink.parse") // 预热缓存
	start := time.Now()
	for i := 0; i < 1000; i++ {
		gen2.Negotiate("deeplink.parse")
	}
	perCall := time.Since(start) / 1000
	// race 插桩下锁操作约几百 ns；1µs 相对 800ms 桥接超时仍可忽略，不拖首帧。
	if perCall > time.Microsecond {
		t.Fatalf("缓存命中的能力位查询应是亚微秒级，实测每次 %s", perCall)
	}
	if gen2.Caps.ProbeCount() != 1 {
		t.Fatal("1000 次查询仍应只有 1 次探测")
	}
	_ = natives
}
