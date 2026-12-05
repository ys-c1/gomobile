package api

import (
	"time"

	"gomobile/internal/bridge"
	"gomobile/internal/thread"
)

// NewCallerForTest 建一个测试用调用器，避免测试里改内部字段。
// 用 Direct 派发，回包在当前线程确定性入队。
func NewCallerForTest(timeout time.Duration) *Caller {
	return bridge.New(timeout, thread.Direct{})
}
