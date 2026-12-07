package readsync

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// 同步链路的哨兵错误，调用方可用 errors.Is 判定。
var (
	// ErrTransport 表示传输层失败（断网、5xx、注入故障等）。
	ErrTransport = errors.New("readsync: 传输失败")
	// ErrOffline 表示设备当前被判定为离线，同步没有发出请求。
	ErrOffline = errors.New("readsync: 设备离线")
	// ErrSyncTimeout 表示单次同步超过配置的请求超时。
	ErrSyncTimeout = errors.New("readsync: 同步超时")
)

// PostAck 是服务端对一条已读回执的确认。
type PostAck struct {
	// OpID 回显客户端幂等键，用于把 Ack 对账回 outbox 条目。
	OpID string `json:"op_id"`
	// Applied 表示该回执是否推动了服务端状态前进；
	// false 表示它是晚到的旧状态，被 LWW 拦下（但投递已确认，outbox 可清除）。
	Applied bool `json:"applied"`
	// Receipt 是服务端该 (user, notification) 的权威当前回执，客户端据此对账。
	Receipt Receipt `json:"receipt"`
}

// PullBatch 是一次“按设备游标拉取”的增量结果。
type PullBatch struct {
	UserID     string    `json:"user_id"`
	DeviceID   string    `json:"device_id"`
	Cursor     int64     `json:"cursor"`
	NextCursor int64     `json:"next_cursor"`
	HasMore    bool      `json:"has_more"`
	Receipts   []Receipt `json:"receipts"`
}

// Transport 是设备与已读服务端之间的协议边界。
//
// 生产环境由原生网络层或 internal/bridge 的桥接调用实现（两个方法对应
// read.post / read.pull 两个 method，载荷为 JSON）；测试与实验用 *Server
// 或故障注入实现。
type Transport interface {
	// PostRead 批量补传已读回执，按请求顺序返回逐条 Ack。
	PostRead(ctx context.Context, receipts []Receipt) ([]PostAck, error)
	// Pull 拉取 userID 下版本号大于 cursor 的变更；deviceID 标识拉取设备。
	Pull(ctx context.Context, userID, deviceID string, cursor int64) (PullBatch, error)
}

// ServerStats 记录服务端侧的调用与耗时，供差值核对。
type ServerStats struct {
	PostCalls         int             `json:"post_calls"`
	PullCalls         int             `json:"pull_calls"`
	PostedReceipts    int             `json:"posted_receipts"` // 真正推动状态前进的回执数
	IdempotentReplays int             `json:"idempotent_replays"`
	StaleRejected     int             `json:"stale_rejected"`
	PostDurations     []time.Duration `json:"-"`
	PullDurations     []time.Duration `json:"-"`
	PullPerDevice     map[string]int  `json:"pull_per_device"`
}

// StatsSnapshot 是统计的副本（耗时切片也拷贝）。
type StatsSnapshot = ServerStats

type userState struct {
	seq    int64
	latest map[string]Receipt // notificationID -> 权威回执
	log    []Receipt          // 追加式版本日志，Version 即用户内单调序号
}

// Server 是内存版已读服务端：最新状态表 + 版本日志 + OpID 幂等表。
//
// 它同时是实验里的“服务端”：可注入延迟与故障，用来核对拉取耗时和
// 弱网重试；生产后端只需实现同样的 Transport 协议。
type Server struct {
	mu sync.Mutex

	// Latency 是每次调用注入的固定延迟（模拟网络 RTT）。
	Latency time.Duration
	// LatencyFunc 非空时按调用名动态给出延迟（用于抖动分布）。
	LatencyFunc func(call string) time.Duration

	// FailNextPosts / FailNextPulls 是接下来多少次调用直接返回故障。
	FailNextPosts int
	FailNextPulls int

	PullLimit int // 单次 Pull 最多返回多少条，<=0 视为 1000

	clock func() time.Time

	users map[string]*userState
	opAck map[string]PostAck // (userID, opID) -> 首次处理的 Ack，幂等重放
	stats ServerStats
}

// NewServer 建内存服务端。
func NewServer() *Server {
	return &Server{
		PullLimit: 1000,
		clock:     time.Now,
		users:     map[string]*userState{},
		opAck:     map[string]PostAck{},
		stats:     ServerStats{PullPerDevice: map[string]int{}},
	}
}

// SetClock 注入时钟（测试用）。
func (s *Server) SetClock(clock func() time.Time) { s.clock = clock }

// FailPosts 让接下来 n 次 PostRead 返回传输故障。
func (s *Server) FailPosts(n int) { s.mu.Lock(); s.FailNextPosts += n; s.mu.Unlock() }

// FailPulls 让接下来 n 次 Pull 返回传输故障。
func (s *Server) FailPulls(n int) { s.mu.Lock(); s.FailNextPulls += n; s.mu.Unlock() }

func (s *Server) nowMS() int64 {
	if s.clock != nil {
		return s.clock().UnixMilli()
	}
	return time.Now().UnixMilli()
}

func (s *Server) waitLatency(ctx context.Context, call string) error {
	d := s.Latency
	if s.LatencyFunc != nil {
		d = s.LatencyFunc(call)
	}
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (s *Server) recordPost(d time.Duration) {
	s.mu.Lock()
	s.stats.PostCalls++
	s.stats.PostDurations = append(s.stats.PostDurations, d)
	s.mu.Unlock()
}

func (s *Server) recordPull(d time.Duration, device string) {
	s.mu.Lock()
	s.stats.PullCalls++
	s.stats.PullDurations = append(s.stats.PullDurations, d)
	if s.stats.PullPerDevice == nil {
		s.stats.PullPerDevice = map[string]int{}
	}
	s.stats.PullPerDevice[device]++
	s.mu.Unlock()
}

func (s *Server) userLocked(userID string) *userState {
	u, ok := s.users[userID]
	if !ok {
		u = &userState{latest: map[string]Receipt{}}
		s.users[userID] = u
	}
	return u
}

// PostRead 实现 Transport。
func (s *Server) PostRead(ctx context.Context, receipts []Receipt) ([]PostAck, error) {
	start := time.Now()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, r := range receipts {
		if err := r.Validate(); err != nil {
			return nil, err
		}
	}

	s.mu.Lock()
	if s.FailNextPosts > 0 {
		s.FailNextPosts--
		s.mu.Unlock()
		s.recordPost(time.Since(start))
		return nil, fmt.Errorf("%w: 注入的 post 故障", ErrTransport)
	}
	s.mu.Unlock()

	if err := s.waitLatency(ctx, "post"); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	acks := make([]PostAck, 0, len(receipts))
	for _, r := range receipts {
		opKey := r.UserID + "\x00" + r.OpID
		if ack, ok := s.opAck[opKey]; ok {
			// 同一 OpID 的重试（常见于 Ack 丢失）：原样回首次 Ack，不新增版本。
			s.stats.IdempotentReplays++
			acks = append(acks, ack)
			continue
		}

		u := s.userLocked(r.UserID)
		cur, exists := u.latest[r.NotificationID]
		if exists && !IsNewer(r, cur) {
			// 晚到的旧状态：不推进状态、不追加日志，但确认投递并回权威现值。
			s.stats.StaleRejected++
			ack := PostAck{OpID: r.OpID, Applied: false, Receipt: cur}
			s.opAck[opKey] = ack
			acks = append(acks, ack)
			continue
		}

		u.seq++
		r.Version = u.seq
		r.ServerAtMS = s.nowMS()
		u.latest[r.NotificationID] = r
		u.log = append(u.log, r)
		s.stats.PostedReceipts++
		ack := PostAck{OpID: r.OpID, Applied: true, Receipt: r}
		s.opAck[opKey] = ack
		acks = append(acks, ack)
	}
	s.stats.PostCalls++
	s.stats.PostDurations = append(s.stats.PostDurations, time.Since(start))
	return acks, nil
}

// Pull 实现 Transport：返回该用户版本日志中 Version > cursor 的条目。
func (s *Server) Pull(ctx context.Context, userID, deviceID string, cursor int64) (PullBatch, error) {
	start := time.Now()
	if err := ctx.Err(); err != nil {
		return PullBatch{}, err
	}

	s.mu.Lock()
	if s.FailNextPulls > 0 {
		s.FailNextPulls--
		s.mu.Unlock()
		s.recordPull(time.Since(start), deviceID)
		return PullBatch{UserID: userID, DeviceID: deviceID, Cursor: cursor},
			fmt.Errorf("%w: 注入的 pull 故障", ErrTransport)
	}
	limit := s.PullLimit
	if limit <= 0 {
		limit = 1000
	}
	s.mu.Unlock()

	if err := s.waitLatency(ctx, "pull"); err != nil {
		return PullBatch{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	batch := PullBatch{UserID: userID, DeviceID: deviceID, Cursor: cursor, NextCursor: cursor}
	u, ok := s.users[userID]
	if ok {
		for _, r := range u.log {
			if r.Version <= cursor {
				continue
			}
			if len(batch.Receipts) >= limit {
				batch.HasMore = true
				break
			}
			batch.Receipts = append(batch.Receipts, r)
			batch.NextCursor = r.Version
		}
		// 若因 limit 截断，游标停在最后一条返回项；HasMore 已置位。
	}
	s.stats.PullCalls++
	s.stats.PullDurations = append(s.stats.PullDurations, time.Since(start))
	if s.stats.PullPerDevice == nil {
		s.stats.PullPerDevice = map[string]int{}
	}
	s.stats.PullPerDevice[deviceID]++
	return batch, nil
}

// Latest 返回某 (user, 通知) 的服务端权威回执（测试与场景核对用）。
func (s *Server) Latest(userID, notificationID string) (Receipt, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[userID]
	if !ok {
		return Receipt{}, false
	}
	r, ok := u.latest[notificationID]
	return r, ok
}

// LogLen 返回某用户版本日志长度。
func (s *Server) LogLen(userID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.users[userID].log)
}

// LatestCount 返回某用户当前有权威已读状态的通知数。
func (s *Server) LatestCount(userID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[userID]
	if !ok {
		return 0
	}
	return len(u.latest)
}

// Stats 返回统计快照。
func (s *Server) Stats() StatsSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.stats
	d.PostDurations = append([]time.Duration(nil), s.stats.PostDurations...)
	d.PullDurations = append([]time.Duration(nil), s.stats.PullDurations...)
	d.PullPerDevice = map[string]int{}
	for k, v := range s.stats.PullPerDevice {
		d.PullPerDevice[k] = v
	}
	return d
}
