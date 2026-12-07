package offline

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
)

// DirBlobFetcher 从本地内容寻址目录读取指纹块。
// 支持两种布局：<root>/<sha256>（扁平）或 <root>/<aa>/<sha256>（分桶）。
// 基准与本地联调时用它模拟发布服务器的 blob 存储。
type DirBlobFetcher struct {
	Root string
}

// Fetch 打开指纹对应文件；文件不存在返回 ErrBlobNotFound 包裹。
func (f *DirBlobFetcher) Fetch(_ context.Context, ref BlobRef) (io.ReadCloser, error) {
	name := string(ref.SHA256)
	candidates := []string{
		filepath.Join(f.Root, name),
		filepath.Join(f.Root, name[:2], name[2:]),
	}
	var lastErr error
	for _, p := range candidates {
		file, err := os.Open(p)
		if err == nil {
			return file, nil
		}
		lastErr = err
	}
	return nil, fmt.Errorf("%w: %s: %v", ErrBlobNotFound, ref.SHA256, lastErr)
}

// MemoryFetcher 是测试用的内存块存储，同时记录每次拉取引用。
type MemoryFetcher struct {
	Blobs   map[Fingerprint][]byte
	Fetches []BlobRef
}

// NewMemoryFetcher 构造内存 fetcher。
func NewMemoryFetcher(blobs map[Fingerprint][]byte) *MemoryFetcher {
	return &MemoryFetcher{Blobs: blobs}
}

// Fetch 实现 BlobFetcher。
func (f *MemoryFetcher) Fetch(_ context.Context, ref BlobRef) (io.ReadCloser, error) {
	f.Fetches = append(f.Fetches, ref)
	b, ok := f.Blobs[ref.SHA256]
	if !ok {
		return nil, &BlobNotFoundError{SHA: ref.SHA256}
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

// BlobNotFoundError 表示块缺失。
type BlobNotFoundError struct{ SHA Fingerprint }

func (e *BlobNotFoundError) Error() string { return "offline: 指纹块不存在: " + string(e.SHA) }
func (e *BlobNotFoundError) Unwrap() error { return ErrBlobNotFound }

// ThrottledReader 按恒定字节速率对读取做节拍限制，用于在本地基准中
// 还原移动网络带宽；同时累计实际消耗在限速等待上的时间。
type ThrottledReader struct {
	r        io.Reader
	bps      int64 // 字节/秒，<=0 不限速
	ctx      context.Context
	start    time.Time
	sent     int64
	waitedNS atomic.Int64
}

// NewThrottledReader 包装 r。bps 为每秒字节数（如 25<<20 表示 25 MiB/s）。
func NewThrottledReader(r io.Reader, bps int64, ctx context.Context) *ThrottledReader {
	return &ThrottledReader{r: r, bps: bps, ctx: ctx, start: time.Now()}
}

// WaitMS 返回累计限速等待毫秒。
func (t *ThrottledReader) WaitMS() int64 { return t.waitedNS.Load() / int64(time.Millisecond) }

func (t *ThrottledReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if n > 0 && t.bps > 0 {
		t.sent += int64(n)
		want := time.Duration(float64(t.sent) / float64(t.bps) * float64(time.Second))
		elapsed := time.Since(t.start)
		if want > elapsed {
			wait := want - elapsed
			// 记录实际睡眠耗时（含调度/定时器粒度偏差），而不是请求值，
			// 这样 WaitMS 才与真实限速墙钟一致。
			sleepStart := time.Now()
			timer := time.NewTimer(wait)
			select {
			case <-timer.C:
			case <-t.ctx.Done():
				timer.Stop()
				t.waitedNS.Add(int64(time.Since(sleepStart)))
				return n, t.ctx.Err()
			}
			t.waitedNS.Add(int64(time.Since(sleepStart)))
		}
	}
	return n, err
}

// ThrottledFetcher 给任意 BlobFetcher 加带宽限制与流量/等待统计。
type ThrottledFetcher struct {
	Inner  BlobFetcher
	BPS    int64
	Ctx    context.Context
	bytes  atomic.Int64
	waitNS atomic.Int64
}

// NewThrottledFetcher 构造限速 fetcher；ctx 用于中断等待。
func NewThrottledFetcher(inner BlobFetcher, bps int64, ctx context.Context) *ThrottledFetcher {
	if ctx == nil {
		ctx = context.Background()
	}
	return &ThrottledFetcher{Inner: inner, BPS: bps, Ctx: ctx}
}

// Bytes 返回经此 fetcher 读取的总字节。
func (t *ThrottledFetcher) Bytes() int64 { return t.bytes.Load() }

// WaitMS 返回累计限速等待毫秒。
func (t *ThrottledFetcher) WaitMS() int64 { return t.waitNS.Load() / int64(time.Millisecond) }

// Fetch 实现 BlobFetcher。
func (t *ThrottledFetcher) Fetch(ctx context.Context, ref BlobRef) (io.ReadCloser, error) {
	rc, err := t.Inner.Fetch(ctx, ref)
	if err != nil {
		return nil, err
	}
	tr := NewThrottledReader(rc, t.BPS, t.Ctx)
	return &throttledReadCloser{
		ThrottledReader: tr,
		rc:              rc,
		outer:           t,
	}, nil
}

type throttledReadCloser struct {
	*ThrottledReader
	rc    io.Closer
	outer *ThrottledFetcher
}

func (c *throttledReadCloser) Read(p []byte) (int, error) {
	n, err := c.ThrottledReader.Read(p)
	if n > 0 {
		c.outer.bytes.Add(int64(n))
	}
	return n, err
}

func (c *throttledReadCloser) Close() error {
	c.outer.waitNS.Add(c.ThrottledReader.waitedNS.Load())
	return c.rc.Close()
}

// CountingFetcher 包装一个 fetcher 并记录调用次数（测试断言「只下一次」）。
type CountingFetcher struct {
	Inner BlobFetcher
	Calls int
	Refs  []BlobRef
}

// Fetch 实现 BlobFetcher。
func (c *CountingFetcher) Fetch(ctx context.Context, ref BlobRef) (io.ReadCloser, error) {
	c.Calls++
	c.Refs = append(c.Refs, ref)
	return c.Inner.Fetch(ctx, ref)
}
