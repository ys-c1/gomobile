package readsync

import (
	"errors"
	"testing"
	"time"

	"gomobile/internal/model"
)

func TestRequiredFieldsContract(t *testing.T) {
	// 必须同步的最小字段集合固定为这五个，任何一个缺失都不能证明已读。
	want := []Field{FieldUserID, FieldNotificationID, FieldDeviceID, FieldOpID, FieldReadAtMS}
	if len(RequiredFields) != len(want) {
		t.Fatalf("RequiredFields 数量变化：%v", RequiredFields)
	}
	for i, f := range want {
		if RequiredFields[i] != f {
			t.Fatalf("第 %d 个必填字段应为 %s，实为 %s", i, f, RequiredFields[i])
		}
	}
	all := SyncFields()
	seen := map[Field]bool{}
	for _, f := range all {
		if seen[f] {
			t.Fatalf("同步字段集合重复：%s", f)
		}
		seen[f] = true
	}
	for _, f := range want {
		if !seen[f] {
			t.Fatalf("完整同步字段集合缺少必填 %s", f)
		}
	}
	if !seen[FieldVersion] || !seen[FieldServerAtMS] {
		t.Fatal("服务端字段 version/server_at_ms 必须在同步集合内")
	}
}

func TestReceiptValidate(t *testing.T) {
	good := Receipt{UserID: "u1", NotificationID: "n1", DeviceID: "p", OpID: "op1", ReadAtMS: 100}
	if err := good.Validate(); err != nil {
		t.Fatalf("完整回执应通过：%v", err)
	}
	cases := map[string]Receipt{
		"缺账号":  {NotificationID: "n1", DeviceID: "p", OpID: "op1", ReadAtMS: 100},
		"缺通知":  {UserID: "u1", DeviceID: "p", OpID: "op1", ReadAtMS: 100},
		"缺设备":  {UserID: "u1", NotificationID: "n1", OpID: "op1", ReadAtMS: 100},
		"缺幂等键": {UserID: "u1", NotificationID: "n1", DeviceID: "p", ReadAtMS: 100},
		"时间戳0": {UserID: "u1", NotificationID: "n1", DeviceID: "p", OpID: "op1"},
	}
	for name, r := range cases {
		err := r.Validate()
		if !errors.Is(err, model.ErrBadOption) {
			t.Fatalf("%s：应包装 ErrBadOption，实为 %v", name, err)
		}
	}
}

func TestLWWStaleDoesNotOverwriteNew(t *testing.T) {
	newer := Receipt{NotificationID: "n", ReadAtMS: 1000, Version: 2, OpID: "new"}
	older := Receipt{NotificationID: "n", ReadAtMS: 500, Version: 1, OpID: "old"}
	if !IsNewer(newer, older) {
		t.Fatal("read_at 更大的应判为新")
	}
	if IsNewer(older, newer) {
		t.Fatal("晚到的旧状态不得判为新")
	}
	if got := Merge(newer, older); got.OpID != "new" {
		t.Fatalf("合并应保留新状态，实为 %+v", got)
	}
	if got := Merge(older, newer); got.OpID != "new" {
		t.Fatalf("反向合并也应保留新状态，实为 %+v", got)
	}

	// 同事件时间看服务端版本，再看设备序号。
	a := Receipt{ReadAtMS: 100, Version: 1}
	b := Receipt{ReadAtMS: 100, Version: 2}
	if !IsNewer(b, a) || IsNewer(a, b) {
		t.Fatal("同 read_at 时 version 大者新")
	}
	c := Receipt{ReadAtMS: 100, Version: 2, ClientSeq: 1}
	d := Receipt{ReadAtMS: 100, Version: 2, ClientSeq: 3}
	if !IsNewer(d, c) {
		t.Fatal("同 version 时 client_seq 大者新")
	}
}

func TestStoreApplyLWW(t *testing.T) {
	s := NewStore()
	if changed, _ := s.Apply(Receipt{NotificationID: "n", ReadAtMS: 10}); !changed {
		t.Fatal("首次应用应 changed")
	}
	if changed, cur := s.Apply(Receipt{NotificationID: "n", ReadAtMS: 5}); changed {
		t.Fatal("旧回执不应触发前进")
	} else if cur.ReadAtMS != 10 {
		t.Fatalf("旧回执覆盖了新状态：%+v", cur)
	}
	if changed, cur := s.Apply(Receipt{NotificationID: "n", ReadAtMS: 20}); !changed || cur.ReadAtMS != 20 {
		t.Fatalf("新回执应前进：changed=%v cur=%+v", changed, cur)
	}
	if !s.IsRead("n") || s.Count() != 1 {
		t.Fatal("已读表状态不对")
	}
}

func TestOutboxDedupRetryAndBackoff(t *testing.T) {
	o := NewOutbox()
	r := Receipt{OpID: "op-1", NotificationID: "n1", ReadAtMS: 1}
	if !o.Add(r, 100) {
		t.Fatal("首次入队应成功")
	}
	if o.Add(r, 101) {
		t.Fatal("同 OpID 重复入队应被拒")
	}
	if o.Add(Receipt{}, 100) {
		t.Fatal("空 OpID 不应入队")
	}
	if o.PendingCount() != 1 {
		t.Fatal("应有 1 条待发")
	}

	items := o.Pending(100, 0, true)
	if len(items) != 1 || items[0].State != OpSending {
		t.Fatalf("取出应标记 sending：%+v", items)
	}
	o.MarkFailed("op-1", 200, errors.New("boom"), Backoff(1, 500*time.Millisecond, 30*time.Second))
	it, _ := o.Get("op-1")
	if it.Attempts != 1 || it.State != OpFailed || it.NextRetryAtMS != 200+500 {
		t.Fatalf("失败记录/退避不对：%+v", it)
	}
	// 非 force 且未到退避时刻：取不出。
	if got := o.Pending(300, 0, false); len(got) != 0 {
		t.Fatalf("退避未到不应自动取出：%d", len(got))
	}
	// 到点后可自动取出；force（手动重试）随时可取。
	if got := o.Pending(200+500+1, 0, false); len(got) != 1 {
		t.Fatalf("退避到点应取出：%d", len(got))
	}
	o.MarkSent([]string{"op-1"}, 400)
	if o.PendingCount() != 0 {
		t.Fatal("确认后 pending 应为 0")
	}
	if b := Backoff(1, time.Second, 30*time.Second); b != time.Second {
		t.Fatalf("首次退避应为 base，实为 %v", b)
	}
	if b := Backoff(10, time.Second, 30*time.Second); b != 30*time.Second {
		t.Fatalf("退避应封顶 max，实为 %v", b)
	}
}
