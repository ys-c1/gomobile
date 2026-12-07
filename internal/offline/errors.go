package offline

import "errors"

// 下载与提交阶段的哨兵错误，调用方可用 errors.Is 判定失败类别。
var (
	// ErrIncompleteDownload 下载字节数少于清单声明（断流/截断）。
	ErrIncompleteDownload = errors.New("offline: 下载不完整")
	// ErrBadHash 下载内容指纹与清单不一致（损坏/篡改/错块）。
	ErrBadHash = errors.New("offline: 内容指纹校验失败")
	// ErrBlobNotFound 内容寻址存储/服务端缺少请求的指纹块。
	ErrBlobNotFound = errors.New("offline: 指纹块不存在")
	// ErrDeltaMismatch 服务端增量清单与本机按目标清单算出的对账计划不一致。
	ErrDeltaMismatch = errors.New("offline: 增量清单与本地指纹对账不一致")
	// ErrVerifyFailed 暂存包分目录校验未全部通过，已拒绝切换。
	ErrVerifyFailed = errors.New("offline: 包完整性校验未通过")
)

// VerifyError 携带分目录校验结果，供调用方输出「哪些目录坏了」。
type VerifyError struct {
	Results []DirResult
}

func (e *VerifyError) Error() string {
	failed := FailedDirs(e.Results)
	return ErrVerifyFailed.Error() + ": 失败目录 " + joinStrings(failed, ",")
}

func (e *VerifyError) Unwrap() error { return ErrVerifyFailed }

func joinStrings(ss []string, sep string) string {
	out := ""
	for i, s := range ss {
		if i > 0 {
			out += sep
		}
		out += s
	}
	return out
}
