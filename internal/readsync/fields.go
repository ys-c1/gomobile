// Package readsync 做通知已读状态的跨设备同步。
//
// 已读只存在本机时，手机上看过的通知在平板上仍是未读，用户会把同一条通知
// 再处理一遍（题设观测：重复阅读占比 31%）。本包把“已读”变成服务端可证明、
// 按设备拉取的事实：
//
//   - MarkRead 先写本机已读表，界面立刻变已读；离线时也一样，不等联网；
//   - 每条首次已读生成带时间戳与幂等键的 Receipt，进入 outbox，联网后补传；
//   - 服务端按 (user_id, notification_id) 保存最新回执，并维护按用户递增的
//     版本日志；每台设备用自己的游标 Pull 增量，即“按设备拉取”；
//   - 合并按 read_at_ms 做 Last-Write-Wins，晚到的旧状态不能盖掉新状态；
//   - SyncOnce/Retry 带请求超时与失败状态，网络差时不会一直转圈，用户可手动重试。
package readsync

import (
	"fmt"
	"strings"

	"gomobile/internal/model"
)

// Field 标识已读同步协议中的一个字段。
type Field string

const (
	// FieldUserID 账号 ID：回执的隔离域，同一账号下的多台设备共享同一份已读。
	FieldUserID Field = "user_id"
	// FieldNotificationID 通知全局唯一 ID（服务端消息 ID），已读状态的主键之一。
	FieldNotificationID Field = "notification_id"
	// FieldDeviceID 产生这次已读的设备 ID：来源证明，也是按设备拉取时的设备身份。
	FieldDeviceID Field = "device_id"
	// FieldOpID 客户端幂等键：一次“首次已读意图”对应一个，补传/重试原样携带。
	FieldOpID Field = "op_id"
	// FieldReadAtMS 用户实际阅读时刻（Unix 毫秒），LWW 的事件时间排序键。
	FieldReadAtMS Field = "read_at_ms"

	// FieldClientSeq 设备内单调序号，断网期间多条已读的先后兜底。
	FieldClientSeq Field = "client_seq"
	// FieldSource 已读来源：点击 / 通知操作 / 滑动 / 批量 / 自动。
	FieldSource Field = "source"
	// FieldVersion 服务端为每次状态前进分配的单调版本号，同时是拉取游标。
	FieldVersion Field = "version"
	// FieldServerAtMS 服务端落库时刻（Unix 毫秒），证明已读确实落到服务端。
	FieldServerAtMS Field = "server_at_ms"
)

// 已读来源取值。
const (
	SourceTap    = "tap"    // 点进通知或列表项
	SourceAction = "action" // 通知上的“已读/处理”按钮
	SourceSwipe  = "swipe"  // 滑动清除
	SourceBatch  = "batch"  // 一键全部已读
	SourceAuto   = "auto"   // 进入会话/详情自动已读
)

// RequiredFields 是“可证明已读”缺一不可的最小字段集合。
//
// 没有 user_id 无法跨账号隔离；没有 notification_id 无法定位是哪条通知；
// 没有 device_id 无法证明是哪台设备读的、也无法按设备拉取；没有 op_id 时
// 超时重试会在服务端产生重复回执；没有 read_at_ms 就无法判定晚到状态的新旧。
var RequiredFields = []Field{
	FieldUserID, FieldNotificationID, FieldDeviceID, FieldOpID, FieldReadAtMS,
}

// OptionalFields 建议携带、不影响一致性判定的字段。
var OptionalFields = []Field{FieldClientSeq, FieldSource}

// ServerFields 由服务端在落库/拉取时补充，客户端上报时留空。
var ServerFields = []Field{FieldVersion, FieldServerAtMS}

// SyncFields 是必须同步的完整字段集合：客户端上报字段 + 可选字段 + 服务端字段。
func SyncFields() []Field {
	out := make([]Field, 0, len(RequiredFields)+len(OptionalFields)+len(ServerFields))
	out = append(out, RequiredFields...)
	out = append(out, OptionalFields...)
	out = append(out, ServerFields...)
	return out
}

// Receipt 是一条已读回执，也是跨设备同步的最小数据单元。
//
// 线上报文用 JSON 字段名；内存里直接用结构体。客户端只填前七个字段，
// Version/ServerAtMS 由服务端分配后随 Ack 与 Pull 回传。
type Receipt struct {
	UserID         string `json:"user_id"`
	NotificationID string `json:"notification_id"`
	DeviceID       string `json:"device_id"`
	OpID           string `json:"op_id"`
	ReadAtMS       int64  `json:"read_at_ms"`
	ClientSeq      int64  `json:"client_seq,omitempty"`
	Source         string `json:"source,omitempty"`
	Version        int64  `json:"version,omitempty"`
	ServerAtMS     int64  `json:"server_at_ms,omitempty"`
}

// Key 返回 (账号, 通知) 维度的状态主键。
func (r Receipt) Key() string { return r.UserID + "\x00" + r.NotificationID }

// Validate 校验必须同步的字段集合是否齐全、时间戳是否合法。
func (r Receipt) Validate() error {
	var missing []string
	if strings.TrimSpace(r.UserID) == "" {
		missing = append(missing, string(FieldUserID))
	}
	if strings.TrimSpace(r.NotificationID) == "" {
		missing = append(missing, string(FieldNotificationID))
	}
	if strings.TrimSpace(r.DeviceID) == "" {
		missing = append(missing, string(FieldDeviceID))
	}
	if strings.TrimSpace(r.OpID) == "" {
		missing = append(missing, string(FieldOpID))
	}
	if r.ReadAtMS <= 0 {
		missing = append(missing, string(FieldReadAtMS)+"(须为正)")
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: 已读回执缺少必填字段 %s", model.ErrBadOption, strings.Join(missing, ", "))
	}
	return nil
}
