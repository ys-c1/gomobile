package readsync

import (
	"sort"
	"sync"
)

// IsNewer 按协议规定的全序判断 incoming 是否比 current 新。
//
// 排序键依次为：
//  1. ReadAtMS：用户真实阅读时刻（事件时间）。设备时钟可能有偏差，所以只作第一键；
//  2. Version：服务端分配的单调版本，给出服务端视角的全序；
//  3. ClientSeq：同一设备内的单调序号，断网补传时兜底；
//  4. OpID：字典序，仅为确定性兜底，正常不会走到。
//
// 关键性质：晚到的旧状态（ReadAtMS 更小）一定返回 false，不能盖掉新状态。
func IsNewer(incoming, current Receipt) bool {
	if incoming.ReadAtMS != current.ReadAtMS {
		return incoming.ReadAtMS > current.ReadAtMS
	}
	if incoming.Version != current.Version {
		return incoming.Version > current.Version
	}
	if incoming.ClientSeq != current.ClientSeq {
		return incoming.ClientSeq > current.ClientSeq
	}
	return incoming.OpID > current.OpID
}

// Merge 做 Last-Write-Wins 合并，返回应当生效的回执。
// 旧回执不会被删除（服务端日志仍保留），但状态表不会回退。
func Merge(current, incoming Receipt) Receipt {
	if IsNewer(incoming, current) {
		return incoming
	}
	return current
}

// Store 是设备本机的已读表：通知 ID -> 当前生效回执。
//
// 一个 Manager 固定属于一个账号/一台设备，因此键用 NotificationID；
// 服务端的多账号状态表用 Receipt.Key()。
type Store struct {
	mu    sync.RWMutex
	reads map[string]Receipt
}

// NewStore 建空已读表。
func NewStore() *Store { return &Store{reads: map[string]Receipt{}} }

// Apply 把一条回执并入本机已读表。LWW 保证旧状态不覆盖新状态；
// 返回 changed 表示本机生效状态是否前进，以及合并后的当前回执。
func (s *Store) Apply(r Receipt) (changed bool, current Receipt) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.reads[r.NotificationID]
	if !ok {
		s.reads[r.NotificationID] = r
		return true, r
	}
	if !IsNewer(r, cur) {
		return false, cur
	}
	merged := Merge(cur, r)
	s.reads[r.NotificationID] = merged
	return true, merged
}

// Get 返回某条通知的当前已读回执。
func (s *Store) Get(notificationID string) (Receipt, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.reads[notificationID]
	return r, ok
}

// IsRead 报告通知是否已在本机标记已读。
func (s *Store) IsRead(notificationID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.reads[notificationID]
	return ok
}

// Count 返回本机已读通知数。
func (s *Store) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.reads)
}

// IDs 返回已读通知 ID 的有序副本，便于测试与报表做确定性核对。
func (s *Store) IDs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := make([]string, 0, len(s.reads))
	for id := range s.reads {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
