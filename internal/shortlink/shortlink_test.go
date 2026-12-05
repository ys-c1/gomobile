package shortlink

import (
	"context"
	"strings"
	"testing"
	"time"

	"gomobile/internal/deeplink"
	"gomobile/internal/model"
)

func newSvc(t *testing.T, clock func() time.Time) (*Service, *MemStore) {
	t.Helper()
	store := NewMemStore()
	svc, err := New(store, "https://s.ex.co/", deeplink.ShortlinkMaxPayload)
	if err != nil {
		t.Fatal(err)
	}
	svc.SetClock(clock)
	return svc, store
}

func TestShortenAndResolve(t *testing.T) {
	base := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return base }
	svc, store := newSvc(t, clock)

	target := "app://shop/item/42?payload=" + strings.Repeat("x", 3000)
	link, err := svc.Shorten(context.Background(), target, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(link, "https://s.ex.co/") {
		t.Fatalf("短链前缀不对：%s", link)
	}
	// 短链本身必须落在深链可靠长度内，否则外置没有意义。
	if len(link) > deeplink.ReliableLen {
		t.Fatalf("短链 %d 字节超过可靠长度 %d", len(link), deeplink.ReliableLen)
	}
	if store.Len() != 1 {
		t.Fatalf("应存 1 条，got %d", store.Len())
	}

	e, err := svc.Resolve(context.Background(), link)
	if err != nil {
		t.Fatal(err)
	}
	if e.Target != target || !e.Expires.Equal(base.Add(time.Hour)) {
		t.Fatalf("解析内容不对：%+v", e)
	}
}

func TestExpiredLinkCannotResolve(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	cur := now
	svc, store := newSvc(t, func() time.Time { return cur })

	link, err := svc.Shorten(context.Background(), "app://shop?x=1", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	// 到期前可解析。
	if _, err := svc.Resolve(context.Background(), link); err != nil {
		t.Fatal(err)
	}
	// 跨过过期时刻：旧链接必须不可解析。
	cur = now.Add(time.Minute + time.Second)
	if _, err := svc.Resolve(context.Background(), link); err != ErrNotFound {
		t.Fatalf("过期链接应返回 ErrNotFound，got %v", err)
	}
	if store.Len() != 0 {
		t.Fatal("惰性解析应清掉过期记录")
	}
}

func TestTTLCapAndDefaults(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	svc, _ := newSvc(t, func() time.Time { return now })

	// ttl<=0 用默认值。
	link, err := svc.Shorten(context.Background(), "app://a", 0)
	if err != nil {
		t.Fatal(err)
	}
	e, _ := svc.Resolve(context.Background(), link)
	if !e.Expires.Equal(now.Add(DefaultTTL)) {
		t.Fatalf("默认 TTL 不对：%v", e.Expires)
	}
	// 超长 TTL 截断到 MaxTTL。
	link2, err := svc.Shorten(context.Background(), "app://b", MaxTTL*2)
	if err != nil {
		t.Fatal(err)
	}
	e2, _ := svc.Resolve(context.Background(), link2)
	if !e2.Expires.Equal(now.Add(MaxTTL)) {
		t.Fatalf("TTL 应被截断到 MaxTTL：%v", e2.Expires)
	}
}

func TestRejectOversizedAndEmpty(t *testing.T) {
	svc, _ := newSvc(t, time.Now)
	if _, err := svc.Shorten(context.Background(), "", time.Hour); err != model.ErrBadOption {
		t.Fatalf("空 target 应拒绝，got %v", err)
	}
	big := strings.Repeat("y", deeplink.ShortlinkMaxPayload+1)
	if _, err := svc.Shorten(context.Background(), big, time.Hour); err != model.ErrBadOption {
		t.Fatalf("超容量应拒绝，got %v", err)
	}
	if _, err := svc.Resolve(context.Background(), "https://s.ex.co/missing"); err != ErrNotFound {
		t.Fatalf("不存在短码应 ErrNotFound，got %v", err)
	}
}

func TestSweepRemovesExpired(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	cur := now
	svc, store := newSvc(t, func() time.Time { return cur })

	for i := 0; i < 3; i++ {
		if _, err := svc.Shorten(context.Background(), "app://x", time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	if store.Len() != 3 {
		t.Fatalf("应有 3 条，got %d", store.Len())
	}
	cur = now.Add(2 * time.Hour)
	if removed := store.Sweep(cur); removed != 3 {
		t.Fatalf("应清扫 3 条，got %d", removed)
	}
	if store.Len() != 0 {
		t.Fatalf("清扫后应为空，got %d", store.Len())
	}
}

func TestNewRejectsBadArgs(t *testing.T) {
	if _, err := New(nil, "https://x/", 10); err != model.ErrBadOption {
		t.Fatal("nil store 应报错")
	}
	if _, err := New(NewMemStore(), "", 10); err != model.ErrBadOption {
		t.Fatal("空 baseURL 应报错")
	}
	if _, err := New(NewMemStore(), "https://x/", 0); err != model.ErrBadOption {
		t.Fatal("非正容量应报错")
	}
}

func TestMemStorePutRejectsNonPositiveTTL(t *testing.T) {
	store := NewMemStore()
	err := store.Put(context.Background(), Entry{Token: "t"}, 0)
	if err != model.ErrBadOption {
		t.Fatalf("非正 TTL 应拒绝，got %v", err)
	}
}
