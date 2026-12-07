package caps

import (
	"sync"
	"time"
)

// Snapshot 是一次能力探测的结果：原生版本加它实际支持的方法集合。
type Snapshot struct {
	NativeVersion string
	Supported     map[string]bool
	At            time.Time
}

// ProbeFunc 向原生层发起一次能力探测（通常走桥接的 __caps__ 方法）。
// 返回错误视为探测失败；协商器对此 fail-closed：可协商方法一律判不支持。
type ProbeFunc func() (Snapshot, error)

// VersionFunc 可选：只读原生版本号，轻量、无桥接开销。
// 返回值变化时缓存立即作废并重新探测，保证原生热升级后能力位随之更新。
type VersionFunc func() string

// Options 控制协商器。
type Options struct {
	TTL time.Duration // 缓存最长有效期；<=0 表示不靠时间作废，只靠版本/事件
}

// Negotiator 缓存能力位，避免每次调用都探测拖慢首帧；
// 同时保证缓存不永久有效：版本变化、显式 Invalidate、TTL 三重作废。
type Negotiator struct {
	probe   ProbeFunc
	version VersionFunc
	ttl     time.Duration

	mu       sync.Mutex
	cached   *Snapshot
	probing  chan struct{} // 非 nil 表示有探测在途，后来者在上面等
	probeCnt int64
}

// New 建协商器。probe 为 nil 时返回空能力位（所有可协商方法降级，永不白屏）。
func New(probe ProbeFunc, opt Options) *Negotiator {
	return &Negotiator{probe: probe, ttl: opt.TTL}
}

// WithVersion 挂上轻量版本读取器，用于原生热升级后自动作废旧缓存。
func (n *Negotiator) WithVersion(v VersionFunc) *Negotiator {
	n.version = v
	return n
}

// Supported 报告当前原生层是否支持该方法。
// 免协商（Gen1 基线）直接放行；未登记方法 fail-closed 判不支持。
func (n *Negotiator) Supported(method string) bool {
	if IsLegacy(method) {
		return true
	}
	snap := n.snapshot()
	if snap == nil {
		return false
	}
	return snap.Supported[method]
}

// MustNegotiate 报告该方法调用前是否必须查能力位。
func MustNegotiate(method string) bool {
	e, ok := Lookup(method)
	if !ok {
		return true // 未登记的新方法：fail-closed
	}
	return e.Negotiate
}

// snapshot 取有效缓存；缓存缺失或失效时合并并发探测（single-flight），首帧只付一次探测成本。
func (n *Negotiator) snapshot() *Snapshot {
	n.mu.Lock()
	if n.cached != nil && !n.staleLocked(n.cached) {
		s := n.cached
		n.mu.Unlock()
		return s
	}
	if n.probing != nil {
		wait := n.probing
		n.mu.Unlock()
		<-wait
		n.mu.Lock()
		s := n.cached
		n.mu.Unlock()
		return s
	}
	wait := make(chan struct{})
	n.probing = wait
	probe := n.probe
	n.mu.Unlock()

	var snap *Snapshot
	if probe != nil {
		if got, err := probe(); err == nil {
			if got.At.IsZero() {
				got.At = time.Now()
			}
			snap = &got
		}
		// 探测失败保持 snap=nil：fail-closed，下次调用会重试。
	}

	n.mu.Lock()
	n.probing = nil
	close(wait)
	n.probeCnt++
	if snap != nil {
		n.cached = snap
	}
	s := n.cached
	n.mu.Unlock()
	return s
}

// staleLocked 判断缓存是否已失效：原生版本变化或超过 TTL。
func (n *Negotiator) staleLocked(s *Snapshot) bool {
	if n.version != nil {
		if v := n.version(); v != "" && v != s.NativeVersion {
			return true
		}
	}
	if n.ttl > 0 && time.Since(s.At) >= n.ttl {
		return true
	}
	return false
}

// Invalidate 显式作废旧缓存（App 回前台、原生进程重建、收到升级广播时调用）。
func (n *Negotiator) Invalidate() {
	n.mu.Lock()
	n.cached = nil
	n.mu.Unlock()
}

// ProbeCount 返回累计探测次数，用于核对“能力位已缓存、没有每次调用都探测”。
func (n *Negotiator) ProbeCount() int64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.probeCnt
}

// CachedVersion 返回当前缓存对应的原生版本，空串表示无有效缓存。
func (n *Negotiator) CachedVersion() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.cached == nil {
		return ""
	}
	return n.cached.NativeVersion
}
