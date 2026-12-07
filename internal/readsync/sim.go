package readsync

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strings"
	"time"
)

// 实验固定常量：同一批轨迹喂给两版，保证“摊开”的是同一输入。
const (
	expUserID    = "u-feedback-31"
	PhoneDevice  = "dev-phone"
	TabletDevice = "dev-tablet"

	repeatGroupN   = 310                                          // 同一通知在手机、平板各读一次：第二次是重复阅读
	singleGroupN   = 380                                          // 只在一台设备读
	unreadGroupN   = 120                                          // 窗口内未读
	totalClickN    = repeatGroupN*2 + singleGroupN                // 1000 次阅读动作
	repeatRate31   = float64(repeatGroupN) / float64(totalClickN) // 0.31
	tickIntervalMS = int64(10 * 60 * 1000)
	horizonMS      = int64(18 * 3600 * 1000)

	// perRepeatHandlingMS 是成本对账用的假设：一次跨设备重复阅读的用户成本
	// （发现未读→点开→确认→处理，约 1.5 秒）。这是模型假设，不是实测值。
	perRepeatHandlingMS = 1500.0
)

const (
	evClick = iota
	evSync
)

// SimEvent 是轨迹里的一个事件：一次点击或一次设备同步周期。
type SimEvent struct {
	AtMS   int64
	Prio   int // 同一时刻同步(0)先于点击(1)，保证拉取先于手势
	Device string
	Kind   int
	NID    string
	ReadAt int64
	Source string
	Role   string // first / cross / solo
}

// Trace 是两版共用的确定性行为轨迹。
type Trace struct {
	Events        []SimEvent
	Notifications int
}

// BuildTrace 构造标定轨迹：重复组的第二次阅读与首次间隔 ≥2 小时，
// 远大于 10 分钟的同步 tick，因此同步版有充足时间把已读推到另一台设备。
func BuildTrace() *Trace {
	evs := make([]SimEvent, 0, totalClickN+2*(horizonMS/tickIntervalMS+1)+repeatGroupN)

	// 周期同步 tick：两台设备各自每 10 分钟一次，t=0 先做首次拉取。
	for t := int64(0); t <= horizonMS; t += tickIntervalMS {
		evs = append(evs,
			SimEvent{AtMS: t, Prio: 0, Device: PhoneDevice, Kind: evSync},
			SimEvent{AtMS: t, Prio: 0, Device: TabletDevice, Kind: evSync},
		)
	}

	addClick := func(at int64, dev, nid, role, source string, immediateSync bool) {
		evs = append(evs, SimEvent{
			AtMS: at, Prio: 1, Device: dev, Kind: evClick,
			NID: nid, ReadAt: at, Source: source, Role: role,
		})
		if immediateSync {
			// 标记后 1ms 触发一次即时同步（模拟“读后立即上报”）。
			evs = append(evs, SimEvent{AtMS: at + 1, Prio: 0, Device: dev, Kind: evSync})
		}
	}

	// 重复组：310 条，每条在两台设备上各有一次点击；首读设备奇偶轮换。
	for i := 0; i < repeatGroupN; i++ {
		nid := fmt.Sprintf("n-repeat-%03d", i)
		firstDev, crossDev := PhoneDevice, TabletDevice
		if i%2 == 1 {
			firstDev, crossDev = TabletDevice, PhoneDevice
		}
		firstAt := int64(60_000) + int64(i)*120_000             // 每 2 分钟一条，约 10.3h 铺完
		crossGap := int64(2*3600_000) + int64((i%13)*17*60_000) // 2h ~ 5.4h
		crossAt := firstAt + crossGap
		addClick(firstAt, firstDev, nid, "first", SourceTap, true)
		addClick(crossAt, crossDev, nid, "cross", SourceTap, false)
	}

	// 单读组：380 条只在一台设备读（手机 230 / 平板 150）。
	for i := 0; i < singleGroupN; i++ {
		nid := fmt.Sprintf("n-single-%03d", i)
		dev := PhoneDevice
		if i >= 230 {
			dev = TabletDevice
		}
		at := int64(300_000) + int64(i)*90_000
		addClick(at, dev, nid, "solo", SourceTap, true)
	}

	sort.SliceStable(evs, func(i, j int) bool {
		if evs[i].AtMS != evs[j].AtMS {
			return evs[i].AtMS < evs[j].AtMS
		}
		return evs[i].Prio < evs[j].Prio
	})
	return &Trace{Events: evs, Notifications: repeatGroupN + singleGroupN + unreadGroupN}
}

// runNoSync 跑“不同步”版：两台设备各持一个本机 Store，互不通信。
// 这就是线上现状：已读状态只存在本机。
func runNoSync(t *Trace) RunMetrics {
	phone, tablet := NewStore(), NewStore()
	m := RunMetrics{Variant: "no-sync", Notifications: t.Notifications}
	readDevices := map[string]map[string]bool{}

	for _, ev := range t.Events {
		if ev.Kind != evClick {
			continue
		}
		m.RawClicks++
		st := phone
		if ev.Device == TabletDevice {
			st = tablet
		}
		r := Receipt{
			UserID: expUserID, NotificationID: ev.NID, DeviceID: ev.Device,
			OpID: "local-" + ev.Device + "-" + ev.NID, ReadAtMS: ev.ReadAt, Source: ev.Source,
		}
		changed, _ := st.Apply(r)
		if !changed {
			m.DuplicateClicks++
			continue
		}
		m.StateChangedClicks++
		if readDevices[ev.NID] == nil {
			readDevices[ev.NID] = map[string]bool{}
			m.FirstReads++
		}
		if readDevices[ev.NID][otherDevice(ev.Device)] {
			// 同一通知已在另一台设备读过：本机仍显示未读，这次是重复阅读。
			m.RepeatReads++
		}
		readDevices[ev.NID][ev.Device] = true
	}
	m.RepeatReadRate = float64(m.RepeatReads) / float64(m.RawClicks)
	return m
}

func otherDevice(d string) string {
	if d == PhoneDevice {
		return TabletDevice
	}
	return PhoneDevice
}

// runSync 跑“同步”版：两台 Manager 共用一个内存服务端，按轨迹的 tick/即时
// 同步事件执行补传与拉取；点击走 MarkRead 的本机即时 + 幂等路径。
func runSync(t *Trace, srv *Server) RunMetrics {
	phone := NewManager(Config{UserID: expUserID, DeviceID: PhoneDevice, Transport: srv, RequestTimeout: 5 * time.Second})
	tablet := NewManager(Config{UserID: expUserID, DeviceID: TabletDevice, Transport: srv, RequestTimeout: 5 * time.Second})
	mgrs := map[string]*Manager{PhoneDevice: phone, TabletDevice: tablet}

	m := RunMetrics{Variant: "sync", Notifications: t.Notifications}
	readDevices := map[string]map[string]bool{}
	bg := context.Background()

	for _, ev := range t.Events {
		if ev.Kind == evSync {
			m.SyncCycles++
			ctx, cancel := context.WithTimeout(bg, 10*time.Second)
			err := mgrs[ev.Device].SyncOnce(ctx)
			cancel()
			if err != nil {
				m.SyncErrors++
			}
			continue
		}

		m.RawClicks++
		mgr := mgrs[ev.Device]
		res, err := mgr.MarkRead(ev.NID, WithReadAtMS(ev.ReadAt), WithSource(ev.Source))
		if err != nil {
			m.SyncErrors++
			continue
		}
		if !res.Changed {
			// 跨设备已读已拉到本机：同一手势被幂等吸收，不产生第二份已读。
			m.DuplicateClicks++
			continue
		}
		m.StateChangedClicks++
		if readDevices[ev.NID] == nil {
			readDevices[ev.NID] = map[string]bool{}
			m.FirstReads++
		}
		if readDevices[ev.NID][otherDevice(ev.Device)] {
			m.RepeatReads++ // 时序保护：理论上标定轨迹下应为 0
		}
		readDevices[ev.NID][ev.Device] = true
	}

	st := srv.Stats()
	m.PostCalls = st.PostCalls
	m.PullCalls = st.PullCalls
	m.ServerReceipts = srv.LatestCount(expUserID)
	m.StaleRejected = st.StaleRejected
	m.IdempotentReplays = st.IdempotentReplays
	m.PullLatencyP50MS = percentile(durationsToMS(st.PullDurations), 50)
	m.PullLatencyP95MS = percentile(durationsToMS(st.PullDurations), 95)
	m.PullLatencyMaxMS, _ = maxMS(st.PullDurations)
	for _, d := range append(append([]time.Duration{}, st.PostDurations...), st.PullDurations...) {
		m.InRunTransportMS += float64(d) / float64(time.Millisecond)
	}
	m.RepeatReadRate = float64(m.RepeatReads) / float64(m.RawClicks)
	return m
}

func maxMS(ds []time.Duration) (float64, bool) {
	if len(ds) == 0 {
		return 0, false
	}
	mx := ds[0]
	for _, d := range ds[1:] {
		if d > mx {
			mx = d
		}
	}
	return float64(mx) / float64(time.Millisecond), true
}

// runLatencyProbe 用带抖动的注入延迟采样真实拉取/上报耗时。
func runLatencyProbe() LatencyProbe {
	rnd := rand.New(rand.NewSource(20261208))
	srv := NewServer()
	base := 8 * time.Millisecond
	srv.LatencyFunc = func(string) time.Duration {
		return base + time.Duration(rnd.Int63n(int64(4*time.Millisecond))) // 8~11ms
	}
	const pulls = 30
	cursor := int64(0)
	for i := 0; i < pulls; i++ {
		b, err := srv.Pull(context.Background(), "probe-user", "probe-dev", cursor)
		if err != nil {
			continue
		}
		cursor = b.NextCursor
	}
	for i := 0; i < 20; i++ {
		_, _ = srv.PostRead(context.Background(), []Receipt{{
			UserID: "probe-user", NotificationID: fmt.Sprintf("p-%02d", i),
			DeviceID: "probe-dev", OpID: fmt.Sprintf("op-p-%02d", i), ReadAtMS: int64(i + 1),
		}})
	}
	st := srv.Stats()
	pullMS := durationsToMS(st.PullDurations)
	postMS := durationsToMS(st.PostDurations)
	return LatencyProbe{
		PullSamples: len(pullMS), PostSamples: len(postMS),
		PullMeanMS: mean(pullMS), PullP50MS: percentile(pullMS, 50),
		PullP95MS: percentile(pullMS, 95), PullMaxMS: percentile(pullMS, 100),
		PostMeanMS: mean(postMS), PostP95MS: percentile(postMS, 95),
		PullSamplesMS: pullMS,
	}
}

// runDupClickBench 测量“重复点击走本机幂等路径”的单次耗时。
func runDupClickBench() DupClickBench {
	m := NewManager(Config{UserID: expUserID, DeviceID: PhoneDevice, Transport: NewServer()})
	if _, err := m.MarkRead("dup", WithReadAtMS(1)); err != nil {
		panic(err)
	}
	const dupN = 50000
	start := time.Now()
	for i := 0; i < dupN; i++ {
		_, _ = m.MarkRead("dup")
	}
	dupNs := float64(time.Since(start).Nanoseconds()) / dupN

	m2 := NewManager(Config{UserID: expUserID, DeviceID: PhoneDevice, Transport: NewServer()})
	const newN = 20000
	start = time.Now()
	for i := 0; i < newN; i++ {
		_, _ = m2.MarkRead(fmt.Sprintf("new-%d", i))
	}
	newNs := float64(time.Since(start).Nanoseconds()) / newN
	return DupClickBench{Iterations: dupN, DupClickNsOp: dupNs, NewReadNsOp: newNs}
}

// blockingTransport 永远阻塞到 ctx 结束，用于验证超时边界。
type blockingTransport struct{}

func (blockingTransport) PostRead(ctx context.Context, _ []Receipt) ([]PostAck, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (blockingTransport) Pull(ctx context.Context, _, _ string, _ int64) (PullBatch, error) {
	<-ctx.Done()
	return PullBatch{}, ctx.Err()
}

func check(name string, ok bool, detail string) Check {
	return Check{Name: name, OK: ok, Detail: detail}
}

// scenarioOfflineBackfill 验证：离线 MarkRead 立即显示，联网后整批补传，平板拉到。
func scenarioOfflineBackfill() ScenarioReport {
	var checks []Check
	srv := NewServer()
	phone := NewManager(Config{UserID: expUserID, DeviceID: PhoneDevice, Transport: srv, RequestTimeout: time.Second})
	phone.SetOnline(false)

	const n = 40
	for i := 0; i < n; i++ {
		res, err := phone.MarkRead(fmt.Sprintf("off-%03d", i), WithReadAtMS(1_700_000_000_000+int64(i)*1000))
		if err != nil || !res.Changed {
			checks = append(checks, check("离线标记应立即生效", false, fmt.Sprintf("i=%d err=%v res=%+v", i, err, res)))
			break
		}
	}
	checks = append(checks, check("离线时本机已读数=40（界面即时显示）", phone.Store().Count() == n,
		fmt.Sprintf("store=%d", phone.Store().Count())))
	checks = append(checks, check("离线操作全部留在 outbox", phone.Outbox().PendingCount() == n,
		fmt.Sprintf("pending=%d", phone.Outbox().PendingCount())))

	phone.SetOnline(true)
	err := phone.Retry(context.Background())
	checks = append(checks, check("联网后手动重试补传成功", err == nil, errString(err)))
	checks = append(checks, check("补传后 outbox 清空", phone.Outbox().PendingCount() == 0,
		fmt.Sprintf("pending=%d", phone.Outbox().PendingCount())))
	checks = append(checks, check("服务端落库 40 条", srv.LatestCount(expUserID) == n,
		fmt.Sprintf("server=%d", srv.LatestCount(expUserID))))

	tablet := NewManager(Config{UserID: expUserID, DeviceID: TabletDevice, Transport: srv, RequestTimeout: time.Second})
	err = tablet.Retry(context.Background())
	checks = append(checks, check("平板按游标拉取到 40 条", err == nil && tablet.Store().Count() == n,
		fmt.Sprintf("err=%v store=%d cursor=%d", err, tablet.Store().Count(), tablet.Cursor())))

	ok := allOK(checks)
	return ScenarioReport{
		Name:   "离线已读即时显示 + 联网补传 + 他设备拉取",
		OK:     ok,
		Detail: fmt.Sprintf("离线标记 %d 条，补传后服务端 %d 条，平板拉取后本机 %d 条", n, srv.LatestCount(expUserID), tablet.Store().Count()),
		Checks: checks,
	}
}

// scenarioStaleLWW 验证：带时间戳的 LWW，晚到旧状态不能盖新状态。
func scenarioStaleLWW() ScenarioReport {
	var checks []Check
	srv := NewServer()
	m := NewManager(Config{UserID: expUserID, DeviceID: PhoneDevice, Transport: srv})
	if _, err := m.MarkRead("lww-1", WithReadAtMS(1000)); err != nil {
		checks = append(checks, check("首读", false, err.Error()))
	}
	if err := m.Retry(context.Background()); err != nil {
		checks = append(checks, check("首读同步", false, err.Error()))
	}

	// 晚到的旧回执：事件时间 500 < 已生效的 1000，且是全新 OpID（延迟补传/旧时钟）。
	stale := Receipt{UserID: expUserID, NotificationID: "lww-1", DeviceID: TabletDevice,
		OpID: "op-stale-old", ReadAtMS: 500, ClientSeq: 1}
	acks, err := srv.PostRead(context.Background(), []Receipt{stale})
	checks = append(checks, check("旧状态投递被确认但不应用", err == nil && len(acks) == 1 && !acks[0].Applied,
		fmt.Sprintf("err=%v acks=%+v", err, acks)))
	cur, _ := srv.Latest(expUserID, "lww-1")
	checks = append(checks, check("服务端权威状态仍是 read_at=1000", cur.ReadAtMS == 1000,
		fmt.Sprintf("server read_at=%d", cur.ReadAtMS)))
	checks = append(checks, check("服务端记录 1 次旧状态拦截", srv.Stats().StaleRejected == 1,
		fmt.Sprintf("stale=%d", srv.Stats().StaleRejected)))

	// 本机合并同样不回退。
	st := NewStore()
	st.Apply(Receipt{NotificationID: "lww-local", ReadAtMS: 2000})
	_, merged := st.Apply(Receipt{NotificationID: "lww-local", ReadAtMS: 1500})
	checks = append(checks, check("本机 LWW：后到旧值不覆盖新值", merged.ReadAtMS == 2000,
		fmt.Sprintf("merged read_at=%d", merged.ReadAtMS)))

	return ScenarioReport{
		Name:   "时间戳 LWW：晚到旧状态不盖新状态",
		OK:     allOK(checks),
		Detail: "新状态 read_at=1000 先生效；read_at=500 的旧回执晚到，服务端与本机均拒绝回退",
		Checks: checks,
	}
}

// scenarioRetryTimeout 验证：故障后手动重试可恢复；超时硬边界不让转圈；离线立即变状态。
func scenarioRetryTimeout() ScenarioReport {
	var checks []Check

	// 1) 先故障一次，手动重试恢复。
	srv := NewServer()
	srv.FailPosts(1)
	m := NewManager(Config{UserID: expUserID, DeviceID: PhoneDevice, Transport: srv, RequestTimeout: time.Second})
	opIDs := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		res, err := m.MarkRead(fmt.Sprintf("retry-%d", i))
		if err != nil {
			checks = append(checks, check("标记", false, err.Error()))
		}
		opIDs = append(opIDs, res.Receipt.OpID)
	}
	err1 := m.Retry(context.Background())
	st1 := m.Snapshot()
	checks = append(checks, check("首次同步遇故障返回错误", err1 != nil, errString(err1)))
	checks = append(checks, check("失败后状态为 Failed 而非一直 Syncing", st1.State == StateFailed,
		fmt.Sprintf("state=%s", st1.State)))
	checks = append(checks, check("状态文案给出手动重试入口", strings.Contains(m.StatusLine(), "重试"), m.StatusLine()))
	if it, ok := m.Outbox().Get(opIDs[0]); ok {
		checks = append(checks, check("失败条目记录尝试次数与退避时刻", it.Attempts >= 1 && it.NextRetryAtMS > 0,
			fmt.Sprintf("attempts=%d next=%d", it.Attempts, it.NextRetryAtMS)))
	}

	err2 := m.Retry(context.Background()) // 故障配额已消耗；手动重试立即忽略退避
	st2 := m.Snapshot()
	checks = append(checks, check("手动重试后同步成功", err2 == nil && st2.State == StateOK,
		fmt.Sprintf("err=%v state=%s", err2, st2.State)))
	checks = append(checks, check("重试后 outbox 清空且服务端 3 条", m.Outbox().PendingCount() == 0 && srv.LatestCount(expUserID) == 3,
		fmt.Sprintf("pending=%d server=%d", m.Outbox().PendingCount(), srv.LatestCount(expUserID))))

	// 2) 传输层永久阻塞 + 80ms 超时：SyncOnce 必须在约一个超时内回到 Failed。
	bm := NewManager(Config{UserID: expUserID, DeviceID: PhoneDevice, Transport: blockingTransport{}, RequestTimeout: 80 * time.Millisecond})
	if _, err := bm.MarkRead("slow-1"); err != nil {
		checks = append(checks, check("慢网标记", false, err.Error()))
	}
	start := time.Now()
	err := bm.Retry(context.Background())
	elapsed := time.Since(start)
	st3 := bm.Snapshot()
	checks = append(checks, check("弱网/阻塞在请求超时内结束（不无限转圈）", err != nil && elapsed < 2*time.Second && st3.State == StateFailed,
		fmt.Sprintf("elapsed=%s state=%s err=%v", elapsed, st3.State, err)))

	// 3) 离线时 SyncOnce 立即给 Offline，不等待。
	om := NewManager(Config{UserID: expUserID, DeviceID: PhoneDevice, Transport: srv})
	om.SetOnline(false)
	if _, err := om.MarkRead("offline-state-1"); err != nil {
		checks = append(checks, check("离线标记", false, err.Error()))
	}
	err = om.Retry(context.Background())
	st4 := om.Snapshot()
	checks = append(checks, check("离线同步立即返回 ErrOffline 且状态为 Offline",
		errors.Is(err, ErrOffline) && st4.State == StateOffline,
		fmt.Sprintf("err=%v state=%s", err, st4.State)))

	return ScenarioReport{
		Name:   "手动重试 / 超时边界 / 离线状态",
		OK:     allOK(checks),
		Detail: "注入 1 次 post 故障后首次失败、第二次手动重试成功；阻塞传输在 80ms 超时后回到 Failed；离线立即进入 Offline",
		Checks: checks,
	}
}

// scenarioIdempotentReplay 验证同一 OpID 重试不产生重复服务端状态/版本。
func scenarioIdempotentReplay() ScenarioReport {
	var checks []Check
	srv := NewServer()
	m := NewManager(Config{UserID: expUserID, DeviceID: PhoneDevice, Transport: srv})
	res, err := m.MarkRead("idem-1", WithReadAtMS(100))
	if err != nil {
		return ScenarioReport{Name: "幂等重试", OK: false, Detail: err.Error()}
	}
	if err := m.Retry(context.Background()); err != nil {
		checks = append(checks, check("首次同步", false, err.Error()))
	}
	logBefore := srv.LogLen(expUserID)

	// Ack 丢失：用同一个 OpID 重发同一条回执（这是一次独立的服务端调用）。
	acks, err := srv.PostRead(context.Background(), []Receipt{res.Receipt})
	checks = append(checks, check("同 OpID 重发命中幂等表", err == nil && len(acks) == 1 && acks[0].OpID == res.Receipt.OpID,
		fmt.Sprintf("err=%v acks=%+v", err, acks)))
	checks = append(checks, check("幂等重放不新增版本日志", srv.LogLen(expUserID) == logBefore && srv.Stats().IdempotentReplays == 1,
		fmt.Sprintf("log=%d replays=%d", srv.LogLen(expUserID), srv.Stats().IdempotentReplays)))

	// 管理器侧 outbox 已空，再点重试不会发起 Post；以重放之后的调用数为基线。
	postCallsBeforeRetry := srv.Stats().PostCalls
	if err := m.Retry(context.Background()); err != nil {
		checks = append(checks, check("空 outbox 重试", false, err.Error()))
	}
	checks = append(checks, check("空队列重试不发起 Post 调用", srv.Stats().PostCalls == postCallsBeforeRetry,
		fmt.Sprintf("postCalls before=%d after=%d", postCallsBeforeRetry, srv.Stats().PostCalls)))

	return ScenarioReport{
		Name:   "幂等键：重试与重复投递不产生重复已读",
		OK:     allOK(checks),
		Detail: fmt.Sprintf("版本日志保持 %d 条，幂等重放 %d 次", logBefore, srv.Stats().IdempotentReplays),
		Checks: checks,
	}
}

func allOK(cs []Check) bool {
	for _, c := range cs {
		if !c.OK {
			return false
		}
	}
	return true
}

func errString(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

// buildRecon 计算重复点击差值与拉取耗时对账。
func buildRecon(no, sync RunMetrics, lp LatencyProbe, db DupClickBench, cm CostModel) Reconciliation {
	r := Reconciliation{
		RepeatReadsNoSync:   no.RepeatReads,
		RepeatReadsSync:     sync.RepeatReads,
		DeltaRepeatReads:    no.RepeatReads - sync.RepeatReads,
		DuplicateClicksSync: sync.DuplicateClicks,
		PullCallsSync:       sync.PullCalls,
		PostCallsSync:       sync.PostCalls,
		WastedRepeatMS:      float64(no.RepeatReads) * cm.PerRepeatHandlingMS,
		ModeledTransportMS:  float64(sync.PullCalls)*lp.PullMeanMS + float64(sync.PostCalls)*lp.PostMeanMS,
		DupClickCostMS:      float64(sync.DuplicateClicks) * db.DupClickNsOp / 1e6,
		PullP95MS:           lp.PullP95MS,
		DupClickNsPerOp:     db.DupClickNsOp,
	}
	r.NetSavingMS = r.WastedRepeatMS - r.ModeledTransportMS - r.DupClickCostMS
	pullP50NS := lp.PullP50MS * 1e6
	if db.DupClickNsOp > 0 {
		r.LatencyGapRatio = pullP50NS / db.DupClickNsOp
	}
	r.LatencyGapMS = lp.PullP50MS - db.DupClickNsOp/1e6
	r.CheckDeltaClicks = r.DeltaRepeatReads == repeatGroupN
	r.CheckSyncZeroRepeat = r.RepeatReadsSync == 0
	r.CheckLatencyGap = r.LatencyGapRatio > 1000
	return r
}

// RunExperiment 跑完整对照实验并汇总报告；测试与 cmd/readsyncexp 共用。
func RunExperiment() *Report {
	rep := &Report{
		Title:         "通知已读跨设备同步：同步 vs 不同步两版对照与差值核对",
		GeneratedAtMS: time.Now().UnixMilli(),
	}
	trace := BuildTrace()
	rep.Calibration = Calibration{
		GivenRepeatRate:     0.31,
		RepeatNotifications: repeatGroupN,
		SingleNotifications: singleGroupN,
		UnreadNotifications: unreadGroupN,
		TotalNotifications:  trace.Notifications,
		TotalClicks:         totalClickN,
		ExpectedRepeatReads: repeatGroupN,
		ExpectedRepeatRate:  repeatRate31,
	}

	rep.NoSync = runNoSync(trace)

	srv := NewServer()
	rep.Sync = runSync(trace, srv)

	rep.Latency = runLatencyProbe()
	rep.DupClick = runDupClickBench()
	rep.CostModel = CostModel{
		PerRepeatHandlingMS: perRepeatHandlingMS,
		Note:                "重复阅读的用户处理成本为模型假设（1.5s/次）；点击数、调用数、延迟均为实测/模拟实测",
	}
	rep.Recon = buildRecon(rep.NoSync, rep.Sync, rep.Latency, rep.DupClick, rep.CostModel)

	rep.Scenarios = []ScenarioReport{
		scenarioOfflineBackfill(),
		scenarioStaleLWW(),
		scenarioRetryTimeout(),
		scenarioIdempotentReplay(),
	}

	checks := []Check{
		check("不同步版重复阅读占比复现题给 31%",
			math.Abs(rep.NoSync.RepeatReadRate-0.31) < 1e-12,
			fmt.Sprintf("no-sync repeat=%d/%d=%.4f", rep.NoSync.RepeatReads, rep.NoSync.RawClicks, rep.NoSync.RepeatReadRate)),
		check("同步版跨设备重复阅读归零",
			rep.Sync.RepeatReads == 0,
			fmt.Sprintf("sync repeatReads=%d，被幂等吸收的重复点击=%d", rep.Sync.RepeatReads, rep.Sync.DuplicateClicks)),
		check("重复点击差值 Δ=310（310 次跨设备重复阅读全部消除）",
			rep.Recon.CheckDeltaClicks,
			fmt.Sprintf("ΔrepeatClicks=%d（no-sync %d → sync %d）", rep.Recon.DeltaRepeatReads, rep.Recon.RepeatReadsNoSync, rep.Recon.RepeatReadsSync)),
		check("重复点击本机处理比一次拉取快 1000 倍以上",
			rep.Recon.CheckLatencyGap,
			fmt.Sprintf("dupClick=%.0f ns/op，pull p50=%.2f ms，比值≈%.0f×，绝对差≈%.2f ms",
				rep.DupClick.DupClickNsOp, rep.Latency.PullP50MS, rep.Recon.LatencyGapRatio, rep.Recon.LatencyGapMS)),
		check("同步净收益为正（消除的重复处理成本 > 拉取/补传成本）",
			rep.Recon.NetSavingMS > 0,
			fmt.Sprintf("浪费 %.0f ms − 传输 %.1f ms − 重复点击 %.3f ms = 净省 %.0f ms",
				rep.Recon.WastedRepeatMS, rep.Recon.ModeledTransportMS, rep.Recon.DupClickCostMS, rep.Recon.NetSavingMS)),
	}
	for _, sc := range rep.Scenarios {
		checks = append(checks, sc.Checks...)
	}
	rep.Checks = checks
	rep.AllPass = allOK(checks)
	return rep
}
