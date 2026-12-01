package api

import "time"

import "gomobile/internal/bridge"

// NewCallerForTest 建一个测试用调用器，避免测试里改内部字段。
func NewCallerForTest(timeout time.Duration) *Caller { return bridge.New(timeout) }
