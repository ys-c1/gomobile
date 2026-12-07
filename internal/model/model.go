// Package model 放移动端桥接共用的类型。
package model

import "errors"

var (
	ErrBadOption = errors.New("参数非法")
	ErrDenied    = errors.New("权限被拒绝")
	ErrTimeout   = errors.New("桥接调用超时")
	ErrQuiet     = errors.New("处于免打扰时段")
)

// PermState 是权限状态。
type PermState int

const (
	Unknown PermState = iota
	Granted
	Denied
	Restricted
)

// String 便于日志。
func (s PermState) String() string {
	switch s {
	case Granted:
		return "granted"
	case Denied:
		return "denied"
	case Restricted:
		return "restricted"
	}
	return "unknown"
}

// Msg 是发往原生层的一条消息。
type Msg struct {
	ID      string
	Method  string
	Payload string
}

// Reply 是原生层回包。
type Reply struct {
	ID      string
	Payload string
	Err     error
}

// Fix 是一个定位采样点。
type Fix struct {
	Lat, Lon  float64
	AccuracyM float64
	AtMS      int64
}

// ErrDuplicate 表示同一消息号已在待发队列或已发送过；重试需走显式重试入口。
var ErrDuplicate = errors.New("重复的消息号")
