package api

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestParseAndDiagnose(t *testing.T) {
	l, err := ParseDeepLink("app://shop/item/42?from=push&a=1")
	if err != nil {
		t.Fatal(err)
	}
	if l.Params["from"] != "push" {
		t.Fatalf("解析不对：%+v", l.Params)
	}

	original := "app://shop/item?a=1&b=2&payload=" + strings.Repeat("x", 64)
	if got := DiagnoseDeepLink(original, original[:40], nil); got != CauseSystemCut {
		t.Fatalf("前缀截断应判系统截断，got=%d", got)
	}
	if got := DiagnoseDeepLink(original, original, l.Params); got != CauseParserDrop {
		t.Fatalf("完整到达却缺键应判解析丢弃，got=%d", got)
	}
}

func TestTruncationPlanAndProbability(t *testing.T) {
	if TruncationProbability(DeepLinkReliableLen) != 0 {
		t.Fatal("可靠长度处概率应为 0")
	}
	if TruncationProbability(DeepLinkMaxPayload) != 1 {
		t.Fatal("远超上界概率应为 1")
	}
	if PlanPayload(100) != DecisionInline {
		t.Fatal("可靠长度内应内联")
	}
	if PlanPayload(DeepLinkReliableLen+1) != DecisionExternalize {
		t.Fatal("超可靠长度应外置")
	}
	if PlanPayload(DeepLinkMaxPayload+1) != DecisionReject {
		t.Fatal("超短链容量应拒绝")
	}
	obs := MeasureTruncation(500, []int{1024, 3072, 8192})
	if len(obs) != 3 || obs[0].Empirical != 0 || obs[2].Empirical != 1 {
		t.Fatalf("标定端点不对：%+v", obs)
	}
}

func TestShortLinkEndToEnd(t *testing.T) {
	svc, err := NewShortLinkService(NewShortLinkMemStore(), "https://s.ex.co", 0)
	if err != nil {
		t.Fatal(err)
	}
	target := "app://shop?payload=" + strings.Repeat("z", 3000)
	link, err := Shorten(context.Background(), svc, target, 60)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(link, "https://s.ex.co/") || len(link) > DeepLinkReliableLen {
		t.Fatalf("短链形态不对：%s", link)
	}
	e, err := ResolveShortLink(context.Background(), svc, link)
	if err != nil || e.Target != target {
		t.Fatalf("解析不对：%+v err=%v", e, err)
	}
}

func TestShortLinkTTLExpiry(t *testing.T) {
	store := NewShortLinkMemStore()
	svc, err := NewShortLinkService(store, "https://s.ex.co", 0)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	cur := now
	svc.SetClock(func() time.Time { return cur })

	link, err := Shorten(context.Background(), svc, "app://x", 60)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveShortLink(context.Background(), svc, link); err != nil {
		t.Fatal(err)
	}
	cur = now.Add(61 * time.Second)
	if _, err := ResolveShortLink(context.Background(), svc, link); err != ErrShortLinkNotFound {
		t.Fatalf("过期应 ErrShortLinkNotFound，got %v", err)
	}
}
