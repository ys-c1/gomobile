package readsync

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"gomobile/internal/model"
)

func newTestManager(t *testing.T, dev string, tr Transport) *Manager {
	t.Helper()
	return NewManager(Config{
		UserID: "u1", DeviceID: dev, Transport: tr,
		RequestTimeout: 2 * time.Second,
	})
}

func TestMarkReadLocalFirstAndDuplicateAbsorbed(t *testing.T) {
	m := newTestManager(t, "phone", NewServer())
	res, err := m.MarkRead("n-1", WithReadAtMS(1000), WithSource(SourceTap))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || res.Reason != ReasonRead || !res.Queued {
		t.Fatalf("首次点击应 changed/queued：%+v", res)
	}
	if !m.IsRead("n-1") {
		t.Fatal("MarkRead 后本机必须立即已读，不依赖网络")
	}
	// 连点三次：全部幂等吸收，不产生新回执/新队列项。
	for i := 0; i < 3; i++ {
		res, err := m.MarkRead("n-1")
		if err != nil {
			t.Fatal(err)
		}
		if res.Changed || res.Reason != ReasonAlreadyRead {
			t.Fatalf("重复点击应 AlreadyRead：%+v", res)
		}
	}
	if m.Outbox().Len() != 1 || m.Outbox().PendingCount() != 1 {
		t.Fatalf("重复点击不得入队：len=%d pending=%d", m.Outbox().Len(), m.Outbox().PendingCount())
	}
	if _, err := m.MarkRead(""); !errors.Is(err, model.ErrBadOption) {
		t.Fatalf("空 nid 应报参数错误，实为 %v", err)
	}
}

func TestSyncRoundTripPhoneToTablet(t *testing.T) {
	srv := NewServer()
	phone := newTestManager(t, PhoneDevice, srv)
	tablet := newTestManager(t, TabletDevice, srv)

	if _, err := phone.MarkRead("n-9", WithReadAtMS(1234)); err != nil {
		t.Fatal(err)
	}
	if err := phone.Retry(context.Background()); err != nil {
		t.Fatalf("手机同步失败：%v", err)
	}
	st := phone.Snapshot()
	if st.State != StateOK || st.Pending != 0 || st.LastSyncAtMS == 0 {
		t.Fatalf("手机状态应为 OK：%+v", st)
	}
	if got, ok := srv.Latest("u1", "n-9"); !ok || got.ReadAtMS != 1234 || got.Version == 0 || got.ServerAtMS == 0 {
		t.Fatalf("服务端应存带版本/时间戳的回执：%+v ok=%v", got, ok)
	}

	// 平板首次拉取（cursor=0）拿到手机的已读。
	if err := tablet.Retry(context.Background()); err != nil {
		t.Fatalf("平板拉取失败：%v", err)
	}
	if !tablet.IsRead("n-9") {
		t.Fatal("平板拉取后应显示已读")
	}
	if tablet.Cursor() != 1 {
		t.Fatalf("游标应推进到 1，实为 %d", tablet.Cursor())
	}
	// 平板再点同一条：命中已读，不产生第二份回执。
	res, _ := tablet.MarkRead("n-9")
	if res.Changed {
		t.Fatal("平板上的重复点击应被吸收")
	}
	if srv.LatestCount("u1") != 1 {
		t.Fatal("服务端状态仍应只有 1 条通知")
	}

	// 第二次拉取无增量，游标不动。
	if err := tablet.Retry(context.Background()); err != nil {
		t.Fatal(err)
	}
	if tablet.Cursor() != 1 {
		t.Fatalf("无增量时游标应保持 1，实为 %d", tablet.Cursor())
	}
}

func TestOfflineMarkReadThenBackfill(t *testing.T) {
	srv := NewServer()
	phone := newTestManager(t, PhoneDevice, srv)
	phone.SetOnline(false)

	for i := 0; i < 20; i++ {
		if _, err := phone.MarkRead("off-"+string(rune('a'+i%26))+"-"+itoa(i), WithReadAtMS(int64(1000+i))); err != nil {
			t.Fatal(err)
		}
	}
	if phone.Store().Count() != 20 {
		t.Fatalf("离线期间本机应即时显示 20 条已读，实为 %d", phone.Store().Count())
	}
	if phone.Outbox().PendingCount() != 20 {
		t.Fatalf("离线操作应全部排队，实为 %d", phone.Outbox().PendingCount())
	}
	err := phone.Retry(context.Background())
	if !errors.Is(err, ErrOffline) || phone.Snapshot().State != StateOffline {
		t.Fatalf("离线 SyncOnce 应立即 ErrOffline/StateOffline：err=%v st=%s", err, phone.Snapshot().State)
	}
	if !strings.Contains(phone.StatusLine(), "离线") {
		t.Fatalf("状态文案应提示离线补传：%s", phone.StatusLine())
	}

	phone.SetOnline(true)
	if err := phone.Retry(context.Background()); err != nil {
		t.Fatalf("联网补传失败：%v", err)
	}
	if phone.Outbox().PendingCount() != 0 || srv.LatestCount("u1") != 20 {
		t.Fatalf("补传后应清空且服务端 20 条：pending=%d server=%d", phone.Outbox().PendingCount(), srv.LatestCount("u1"))
	}
}

func TestRetryAfterFailureAndStatusNotSpinning(t *testing.T) {
	srv := NewServer()
	srv.FailPosts(1)
	m := newTestManager(t, "phone", srv)
	for i := 0; i < 3; i++ {
		if _, err := m.MarkRead("r-" + itoa(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Retry(context.Background()); err == nil {
		t.Fatal("注入故障时首次重试应失败")
	}
	st := m.Snapshot()
	if st.State != StateFailed {
		t.Fatalf("失败后应为 StateFailed，实为 %s", st.State)
	}
	line := m.StatusLine()
	if !strings.Contains(line, "重试") {
		t.Fatalf("失败文案必须给手动重试入口：%s", line)
	}
	if st.State == StateSyncing {
		t.Fatal("调用返回后不应停在 Syncing（不能一直转圈）")
	}
	if err := m.Retry(context.Background()); err != nil {
		t.Fatalf("故障恢复后手动重试应成功：%v", err)
	}
	if m.Snapshot().State != StateOK || m.Outbox().PendingCount() != 0 {
		t.Fatalf("重试成功后状态应 OK 且队列空：%+v", m.Snapshot())
	}
}

func TestSyncTimeoutBounded(t *testing.T) {
	m := NewManager(Config{
		UserID: "u1", DeviceID: "phone", Transport: blockingTransport{},
		RequestTimeout: 60 * time.Millisecond,
	})
	if _, err := m.MarkRead("slow"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err := m.Retry(context.Background())
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("阻塞传输应导致超时错误")
	}
	if elapsed > time.Second {
		t.Fatalf("同步必须受超时约束，耗时 %v", elapsed)
	}
	if m.Snapshot().State != StateFailed {
		t.Fatalf("超时后应回到 Failed，实为 %s", m.Snapshot().State)
	}
}

func TestStalePullDoesNotDowngradeLocal(t *testing.T) {
	srv := NewServer()
	m := newTestManager(t, "phone", srv)
	if _, err := m.MarkRead("lww", WithReadAtMS(2000)); err != nil {
		t.Fatal(err)
	}
	if err := m.Retry(context.Background()); err != nil {
		t.Fatal(err)
	}
	// 直接向服务端塞一条更新的他设备状态（read_at=3000）并让本机拉到。
	if _, err := srv.PostRead(context.Background(), []Receipt{{
		UserID: "u1", NotificationID: "lww", DeviceID: TabletDevice,
		OpID: "op-tablet-new", ReadAtMS: 3000,
	}}); err != nil {
		t.Fatal(err)
	}
	// 再塞一条晚到旧状态（read_at=100），服务端应拦截。
	acks, err := srv.PostRead(context.Background(), []Receipt{{
		UserID: "u1", NotificationID: "lww", DeviceID: TabletDevice,
		OpID: "op-tablet-old", ReadAtMS: 100,
	}})
	if err != nil || acks[0].Applied {
		t.Fatalf("旧状态应被服务端 LWW 拦截：%+v err=%v", acks, err)
	}
	if err := m.Retry(context.Background()); err != nil {
		t.Fatal(err)
	}
	cur, ok := m.Store().Get("lww")
	if !ok || cur.ReadAtMS != 3000 {
		t.Fatalf("本机应保留最新 read_at=3000，实为 %+v ok=%v", cur, ok)
	}
}

func TestServerIdempotentOpReplay(t *testing.T) {
	srv := NewServer()
	r := Receipt{UserID: "u1", NotificationID: "n", DeviceID: "p", OpID: "op-x", ReadAtMS: 1}
	acks1, err := srv.PostRead(context.Background(), []Receipt{r})
	if err != nil || acks1[0].Receipt.Version != 1 {
		t.Fatalf("首次上报异常：%+v err=%v", acks1, err)
	}
	acks2, err := srv.PostRead(context.Background(), []Receipt{r})
	if err != nil {
		t.Fatal(err)
	}
	if srv.Stats().IdempotentReplays != 1 || srv.LogLen("u1") != 1 || acks2[0].Receipt.Version != 1 {
		t.Fatalf("同 OpID 重放应幂等：replays=%d log=%d ack=%+v",
			srv.Stats().IdempotentReplays, srv.LogLen("u1"), acks2[0])
	}
}

// itoa 是测试里的小工具，避免每个用例都引 strconv。
func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b [20]byte
	pos := len(b)
	for i > 0 {
		pos--
		b[pos] = byte('0' + i%10)
		i /= 10
	}
	return string(b[pos:])
}
