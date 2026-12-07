package readsync

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"gomobile/internal/model"
)

// 默认同步参数。
const (
	defaultRequestTimeout = 2 * time.Second // 单次 Post/Pull 的硬超时：弱网下不会无限转圈
	defaultInitialBackoff = 500 * time.Millisecond
	defaultMaxBackoff     = 30 * time.Second
	defaultPullLimit      = 500
)

// SyncState 是已读同步对 UI 暴露的状态机。
type SyncState int

const (
	// StateIdle 尚未执行过一次同步。
	StateIdle SyncState = iota
	// StateSyncing 正在同步（UI 可显示转圈，但受 RequestTimeout 约束必然结束）。
	StateSyncing
	// StateOK 最近一次 SyncOnce 成功，outbox 已空。
	StateOK
	// StateFailed 最近一次同步失败，UI 应展示“重试”按钮而不是继续转圈。
	StateFailed
	// StateOffline 设备离线：已读仍在本机即时生效，操作留在 outbox 待补传。
	StateOffline
)

// String 返回中文状态名，直接可用于日志。
func (s SyncState) String() string {
	switch s {
	case StateSyncing:
		return "同步中"
	case StateOK:
		return "已同步"
	case StateFailed:
		return "同步失败"
	case StateOffline:
		return "离线待补传"
	}
	return "未同步"
}

// Status 是 Manager 对外的只读状态快照。
type Status struct {
	State        SyncState `json:"state"`
	StateText    string    `json:"state_text"`
	Pending      int       `json:"pending"`
	Cursor       int64     `json:"cursor"`
	LastSyncAtMS int64     `json:"last_sync_at_ms,omitempty"`
	LastError    string    `json:"last_error,omitempty"`
	PullCycles   int       `json:"pull_cycles"`
	PostCycles   int       `json:"post_cycles"`
}

// MarkReason 说明一次点击的结果。
const (
	ReasonRead        = "read"         // 首次已读，已写本机并入队
	ReasonAlreadyRead = "already-read" // 本机已是已读：重复点击被幂等吸收
)

// MarkResult 是 MarkRead 的结果。
type MarkResult struct {
	// Changed 表示本机已读状态是否前进；false 即重复点击。
	Changed bool `json:"changed"`
	// Reason 取值 ReasonRead / ReasonAlreadyRead。
	Reason string `json:"reason"`
	// Receipt 是本次生效的回执（重复点击时为已有的那条）。
	Receipt Receipt `json:"receipt"`
	// Queued 表示回执已进入补传 outbox（本机显示不依赖网络）。
	Queued bool `json:"queued"`
}

// MarkOption 调整一次 MarkRead 的行为（实验注入事件时间/来源）。
type MarkOption func(*markConfig)

type markConfig struct {
	readAtMS int64
	source   string
}

// WithReadAtMS 指定阅读事件时间（毫秒）；不传则用时钟当前时间。
func WithReadAtMS(ms int64) MarkOption {
	return func(c *markConfig) { c.readAtMS = ms }
}

// WithSource 指定已读来源。
func WithSource(source string) MarkOption {
	return func(c *markConfig) { c.source = source }
}

// Config 是 Manager 的参数。
type Config struct {
	UserID    string
	DeviceID  string
	Transport Transport

	// NowMS 注入时钟（测试/实验用）；默认 time.Now。
	NowMS func() int64
	// Online 返回设备是否在线；nil 视为始终在线。
	Online func() bool

	RequestTimeout time.Duration // 默认 2s
	InitialBackoff time.Duration // 默认 500ms
	MaxBackoff     time.Duration // 默认 30s
	PullLimit      int           // 默认 500
}

func (c *Config) defaults() {
	if c.NowMS == nil {
		c.NowMS = func() int64 { return time.Now().UnixMilli() }
	}
	if c.RequestTimeout <= 0 {
		c.RequestTimeout = defaultRequestTimeout
	}
	if c.InitialBackoff <= 0 {
		c.InitialBackoff = defaultInitialBackoff
	}
	if c.MaxBackoff <= 0 {
		c.MaxBackoff = defaultMaxBackoff
	}
	if c.PullLimit <= 0 {
		c.PullLimit = defaultPullLimit
	}
}

// Manager 是单台设备上的已读同步器：本机已读表 + 补传 outbox + 拉取游标。
type Manager struct {
	cfg Config

	store   *Store
	outbox  *Outbox
	online  atomic.Bool
	opSeq   atomic.Int64
	syncMu  sync.Mutex // 串行化 SyncOnce，避免重试与定时同步并发
	stateMu sync.Mutex // 保护 status / cursor
	status  Status
	cursor  int64
}

// NewManager 建设备同步器。
func NewManager(cfg Config) *Manager {
	cfg.defaults()
	m := &Manager{
		cfg:    cfg,
		store:  NewStore(),
		outbox: NewOutbox(),
		status: Status{State: StateIdle, StateText: StateIdle.String()},
	}
	m.online.Store(true)
	return m
}

// Store 暴露本机已读表（测试与实验核对用）。
func (m *Manager) Store() *Store { return m.store }

// Outbox 暴露补传队列（测试与实验核对用）。
func (m *Manager) Outbox() *Outbox { return m.outbox }

// SetOnline 切换在线状态。离线期间 MarkRead 照常即时生效，同步直接进入
// StateOffline 而不是发起一个注定失败的长等待。
func (m *Manager) SetOnline(online bool) { m.online.Store(online) }

func (m *Manager) isOnline() bool {
	if !m.online.Load() {
		return false
	}
	if m.cfg.Online != nil && !m.cfg.Online() {
		return false
	}
	return true
}

// MarkRead 记录一条通知已读。
//
// 这是本地操作：先写本机已读表（UI 立即变已读，离线同样生效），再把回执
// 放入 outbox 等待补传。对同一条通知的重复点击直接返回 AlreadyRead，
// 不产生新回执、不进队列——重复点击在状态层被幂等吸收。
func (m *Manager) MarkRead(notificationID string, opts ...MarkOption) (MarkResult, error) {
	if notificationID == "" {
		return MarkResult{}, fmt.Errorf("%w: notification_id 为空", model.ErrBadOption)
	}
	mc := markConfig{source: SourceTap}
	for _, opt := range opts {
		opt(&mc)
	}
	nowMS := m.cfg.NowMS()
	if mc.readAtMS <= 0 {
		mc.readAtMS = nowMS
	}

	// 本机已是已读：重复点击，幂等返回。
	if cur, ok := m.store.Get(notificationID); ok {
		return MarkResult{Changed: false, Reason: ReasonAlreadyRead, Receipt: cur, Queued: m.outbox.PendingCount() > 0}, nil
	}

	seq := m.opSeq.Add(1)
	r := Receipt{
		UserID:         m.cfg.UserID,
		NotificationID: notificationID,
		DeviceID:       m.cfg.DeviceID,
		OpID:           fmt.Sprintf("op-%s-%d", m.cfg.DeviceID, seq),
		ReadAtMS:       mc.readAtMS,
		ClientSeq:      seq,
		Source:         mc.source,
	}
	if err := r.Validate(); err != nil {
		return MarkResult{}, err
	}

	// 先落本机：用户立刻看到已读。
	m.store.Apply(r)
	// 再进补传队列：联网/手动重试时批量补传。
	m.outbox.Add(r, nowMS)
	return MarkResult{Changed: true, Reason: ReasonRead, Receipt: r, Queued: true}, nil
}

// IsRead 是 UI 查询本机已读态的入口。
func (m *Manager) IsRead(notificationID string) bool { return m.store.IsRead(notificationID) }

// Cursor 返回当前拉取游标。
func (m *Manager) Cursor() int64 {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.cursor
}

// Snapshot 返回同步状态快照。
func (m *Manager) Snapshot() Status {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	st := m.status
	st.Pending = m.outbox.PendingCount()
	st.Cursor = m.cursor
	st.StateText = st.State.String()
	return st
}

// StatusLine 返回可直接渲染给用户的一行状态文案。
//
// 约定：只有 StateSyncing 对应转圈；StateFailed 必须给出“重试”入口；
// StateOffline 明确告知已在本机标记、会补传。
func (m *Manager) StatusLine() string {
	st := m.Snapshot()
	switch st.State {
	case StateSyncing:
		return "正在同步已读…"
	case StateOffline:
		return fmt.Sprintf("当前离线：%d 条已读已在本机生效，联网后自动补传", st.Pending)
	case StateFailed:
		if st.LastError != "" {
			return fmt.Sprintf("同步失败（%s），可点击重试；待补传 %d 条", st.LastError, st.Pending)
		}
		return fmt.Sprintf("同步失败，可点击重试；待补传 %d 条", st.Pending)
	case StateOK:
		if st.LastSyncAtMS > 0 {
			return "已读已同步 · " + time.UnixMilli(st.LastSyncAtMS).Format("15:04:05")
		}
		return "已读已同步"
	default:
		if st.Pending > 0 {
			return fmt.Sprintf("%d 条已读待同步", st.Pending)
		}
		return "已读仅在本机"
	}
}

// Retry 是用户手动重试按钮的入口：立即跑一次完整同步，忽略退避时刻，
// 但仍受 RequestTimeout 约束，弱网下也会在超时后回到失败态而不是一直转圈。
func (m *Manager) Retry(ctx context.Context) error { return m.SyncOnce(ctx) }

// SyncOnce 执行一轮“补传 outbox + 按游标拉取”。
// 串行化；已有一轮在跑时直接返回 nil（UI 重复触发不会并发打服务端）。
func (m *Manager) SyncOnce(ctx context.Context) error {
	if m.cfg.Transport == nil {
		m.setState(StateFailed, "未配置同步传输", 0)
		return fmt.Errorf("%w: 未配置 Transport", ErrTransport)
	}
	if !m.syncMu.TryLock() {
		return nil
	}
	defer m.syncMu.Unlock()

	if !m.isOnline() {
		m.setState(StateOffline, "", 0)
		return fmt.Errorf("%w", ErrOffline)
	}

	m.setState(StateSyncing, "", 0)

	// 每一轮都有硬超时：传输层/弱网卡住时，状态机必然回到 Failed。
	ctx, cancel := context.WithTimeout(ctx, m.cfg.RequestTimeout)
	defer cancel()

	var errs []error
	nowMS := m.cfg.NowMS()

	// 1) 补传（手动/周期同步都 force，退避只服务后台自动泵）。
	if err := m.flushOutbox(ctx, nowMS); err != nil {
		errs = append(errs, err)
	}

	// 2) 按设备游标增量拉取。
	batch, err := m.cfg.Transport.Pull(ctx, m.cfg.UserID, m.cfg.DeviceID, m.Cursor())
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("%w: %v", ErrSyncTimeout, err)
		}
		errs = append(errs, err)
	} else {
		m.applyPull(batch)
		m.bumpCycles(true)
	}

	if len(errs) > 0 {
		msg := joinErrors(errs)
		m.setState(StateFailed, msg, nowMS)
		return errors.New(msg)
	}
	m.setState(StateOK, "", nowMS)
	return nil
}

// flushOutbox 取出全部待发条目批量上报，并按 Ack 对账本机状态与队列。
func (m *Manager) flushOutbox(ctx context.Context, nowMS int64) error {
	items := m.outbox.Pending(nowMS, 0, true)
	if len(items) == 0 {
		return nil
	}
	receipts := make([]Receipt, len(items))
	ids := make([]string, len(items))
	for i, it := range items {
		receipts[i] = it.Receipt
		ids[i] = it.Receipt.OpID
	}
	m.bumpCycles(false)

	acks, err := m.cfg.Transport.PostRead(ctx, receipts)
	if err != nil {
		backoff := Backoff(items[0].Attempts+1, m.cfg.InitialBackoff, m.cfg.MaxBackoff)
		for _, id := range ids {
			m.outbox.MarkFailed(id, nowMS, err, backoff)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("%w: %v", ErrSyncTimeout, err)
		}
		return err
	}

	// 正常按请求顺序返回 Ack；数量不一致时退化为按 OpID 对账。
	byOp := make(map[string]PostAck, len(acks))
	for _, ack := range acks {
		byOp[ack.OpID] = ack
	}
	for i, it := range items {
		ack, ok := byOp[it.Receipt.OpID]
		if !ok && i < len(acks) {
			ack = acks[i]
		}
		m.outbox.MarkSent([]string{it.Receipt.OpID}, nowMS)
		if ok || i < len(acks) {
			// 用服务端权威回执做 LWW 对账（可能是更新的他设备状态）。
			m.store.Apply(ack.Receipt)
		}
	}
	return nil
}

// applyPull 把增量回执按 LWW 并入本机，并推进游标。
func (m *Manager) applyPull(batch PullBatch) {
	for _, r := range batch.Receipts {
		m.store.Apply(r)
	}
	m.stateMu.Lock()
	m.cursor = batch.NextCursor
	m.status.Cursor = batch.NextCursor
	m.stateMu.Unlock()
}

func (m *Manager) setState(state SyncState, lastErr string, syncAtMS int64) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.status.State = state
	m.status.StateText = state.String()
	m.status.LastError = lastErr
	if syncAtMS > 0 && state == StateOK {
		m.status.LastSyncAtMS = syncAtMS
	}
	m.status.Pending = m.outbox.PendingCount()
}

func (m *Manager) bumpCycles(pull bool) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if pull {
		m.status.PullCycles++
	} else {
		m.status.PostCycles++
	}
}

// joinErrors 把一轮里的多个失败压成一条可读信息。
func joinErrors(errs []error) string {
	parts := make([]string, 0, len(errs))
	for _, e := range errs {
		if e != nil {
			parts = append(parts, e.Error())
		}
	}
	return fmt.Sprintf("同步未完成：%s", joinStrings(parts, "; "))
}

func joinStrings(ss []string, sep string) string {
	if len(ss) == 0 {
		return ""
	}
	out := ss[0]
	for _, s := range ss[1:] {
		out += sep + s
	}
	return out
}
