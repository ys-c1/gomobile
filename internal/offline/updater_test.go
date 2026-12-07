package offline

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// scenario 构造 v1/v2/v3 三版小资源树：
// assets/js/a.js 在三个版本中内容都不同（用于跨版本跳级与中间块折叠验证）。
type scenario struct {
	t      *testing.T
	root   string
	v1Dir  string
	v2Dir  string
	v3Dir  string
	store  *Store
	pub    ed25519.PublicKey
	priv   ed25519.PrivateKey
	m1     *Manifest
	m2     *Manifest
	m3     *Manifest
	raw1   []byte
	raw2   []byte
	raw3   []byte
	d12    *DeltaManifest
	d13    *DeltaManifest
	rawD12 []byte
	rawD13 []byte
}

func newScenario(t *testing.T) *scenario {
	t.Helper()
	root := t.TempDir()
	s := &scenario{t: t, root: root}
	s.v1Dir = filepath.Join(root, "server", "pkg-v1")
	s.v2Dir = filepath.Join(root, "server", "pkg-v2")
	s.v3Dir = filepath.Join(root, "server", "pkg-v3")

	v1 := map[string][]byte{
		"shell/index.html":    []byte("shell-v1"),
		"pages/home/hero.jpg": []byte("hero-v1"),
		"pages/shop/p.jpg":    []byte("shop-pic-v1"),
		"assets/js/a.js":      []byte("a-content-v1"),
		"assets/js/b.js":      []byte("b-stable"),
		"data/c.json":         []byte(`{"v":1}`),
	}
	v2 := map[string][]byte{
		"shell/index.html":    []byte("shell-v1"), // 不变
		"pages/home/hero.jpg": []byte("hero-v2"),
		"pages/shop/p.jpg":    []byte("shop-pic-v2"),
		"assets/js/a.js":      []byte("a-content-v2-intermediate"), // 中间版本内容
		"assets/js/b.js":      []byte("b-stable"),
		"data/c.json":         []byte(`{"v":2}`),
		"pages/mine/m.jpg":    []byte("mine-new-v2"), // 新增
	}
	v3 := map[string][]byte{
		"shell/index.html":    []byte("shell-v3"),
		"pages/home/hero.jpg": []byte("hero-v2"),
		"pages/shop/p.jpg":    []byte("shop-pic-v3"),
		"assets/js/a.js":      []byte("a-content-v3-final"), // 再次变化
		"assets/js/b.js":      []byte("b-stable"),
		"data/c.json":         []byte(`{"v":3}`),
		"pages/mine/m.jpg":    []byte("mine-new-v2"),
	}
	writeFiles(t, s.v1Dir, v1)
	writeFiles(t, s.v2Dir, v2)
	writeFiles(t, s.v3Dir, v3)

	s.pub, s.priv = testKeyPair(t)
	s.m1, s.raw1 = signedManifestFromTree(t, s.v1Dir, "p", "1.0.0", 1, s.priv)
	s.m2, s.raw2 = signedManifestFromTree(t, s.v2Dir, "p", "1.1.0", 2, s.priv)
	s.m3, s.raw3 = signedManifestFromTree(t, s.v3Dir, "p", "1.2.0", 3, s.priv)

	s.d12 = BuildDelta(s.m1, s.m2)
	s.d13 = BuildDelta(s.m1, s.m3)
	if err := s.d12.Sign("k", s.priv); err != nil {
		t.Fatal(err)
	}
	if err := s.d13.Sign("k", s.priv); err != nil {
		t.Fatal(err)
	}
	s.rawD12 = mustJSON(t, s.d12)
	s.rawD13 = mustJSON(t, s.d13)

	store, err := OpenStore(filepath.Join(root, "client-store"))
	if err != nil {
		t.Fatal(err)
	}
	s.store = store
	if _, err := store.SeedCurrentFromTree(s.m1, s.v1Dir); err != nil {
		t.Fatalf("种子安装 v1: %v", err)
	}
	return s
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (s *scenario) v2Blobs() map[Fingerprint][]byte { return blobsFromTree(s.t, s.m2, s.v2Dir) }
func (s *scenario) v3Blobs() map[Fingerprint][]byte { return blobsFromTree(s.t, s.m3, s.v3Dir) }

func (s *scenario) currentVersion() string {
	st, err := s.store.State()
	if err != nil {
		s.t.Fatal(err)
	}
	if st.Current == nil {
		return ""
	}
	return st.Current.Version
}

func (s *scenario) newUpdater(fetcher BlobFetcher) *Updater {
	return &Updater{Store: s.store, Pub: s.pub, Fetch: fetcher}
}

// TestUpdaterDeltaEndToEnd 验证 v1->v2 增量升级全链路：
// 只拉指纹缺失块、CAS 复用未变块、分目录校验通过、原子切换指针、旧版收为 Previous。
func TestUpdaterDeltaEndToEnd(t *testing.T) {
	s := newScenario(t)
	mem := NewMemoryFetcher(s.v2Blobs())
	counter := &CountingFetcher{Inner: mem}
	u := s.newUpdater(counter)

	rep, err := u.Update(context.Background(), s.raw2, s.rawD12)
	if err != nil {
		t.Fatalf("增量升级失败: %v", err)
	}
	if !rep.Committed || rep.ToVersion != "1.1.0" {
		t.Fatalf("提交结果错误: committed=%v to=%s", rep.Committed, rep.ToVersion)
	}
	wantBlobs := s.d12.RequiredBlobs()
	if rep.FetchedBlobs != len(wantBlobs) || counter.Calls != len(wantBlobs) {
		t.Fatalf("应下载 %d 个缺失块（实际 report=%d calls=%d）", len(wantBlobs), rep.FetchedBlobs, counter.Calls)
	}
	if rep.FetchedBytes != s.d12.RequiredBytes() {
		t.Fatalf("下载字节 %d != 增量声明 %d", rep.FetchedBytes, s.d12.RequiredBytes())
	}
	if rep.ReusedBlobs != 0 {
		// RequiredBlobs 全是变更块，v1 CAS 中不应命中。
		t.Fatalf("变更块不应命中 CAS，reused=%d", rep.ReusedBlobs)
	}
	if !AllDirsOK(rep.DirResults) {
		t.Fatalf("暂存包分目录校验未全过: %+v", rep.DirResults)
	}
	if got := s.currentVersion(); got != "1.1.0" {
		t.Fatalf("当前版本应为 1.1.0，实为 %s", got)
	}
	st, _ := s.store.State()
	if st.Previous == nil || st.Previous.Version != "1.0.0" {
		t.Fatalf("旧版本应保留为 Previous 供回退: %+v", st.Previous)
	}
	// 当前包清单可离线验签且全部目录健康。
	cur, ptr, err := s.store.CurrentManifest()
	if err != nil {
		t.Fatal(err)
	}
	if err := cur.Verify(s.pub); err != nil {
		t.Fatalf("当前清单离线验签失败: %v", err)
	}
	if !AllDirsOK(VerifyPackage(ptr.PkgDir, cur)) {
		t.Fatal("提交后的当前包分目录校验应全部通过")
	}
	// 变更文件内容确实是 v2。
	b, err := os.ReadFile(filepath.Join(ptr.PkgDir, "assets/js/a.js"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "a-content-v2-intermediate" {
		t.Fatalf("当前 a.js 内容错误: %q", string(b))
	}
	// 未变文件通过硬链接物化且内容正确。
	b, err = os.ReadFile(filepath.Join(ptr.PkgDir, "assets/js/b.js"))
	if err != nil || string(b) != "b-stable" {
		t.Fatalf("未变文件内容错误: %q err=%v", string(b), err)
	}

	// 再次对同一目标升级：目标已是当前版本，幂等空操作，不发起任何请求。
	callsBefore := counter.Calls
	rep2, err := u.Update(context.Background(), s.raw2, s.rawD12)
	if err != nil {
		t.Fatalf("重复升级应幂等成功: %v", err)
	}
	if counter.Calls != callsBefore || rep2.FetchedBlobs != 0 {
		t.Fatalf("已是目标版本时不应再下载: calls %d->%d", callsBefore, counter.Calls)
	}
}

// TestUpdaterFailuresKeepOldPackage 覆盖所有「下载/清单不可信」情形：
// 任何失败都不得切换 state 指针，旧包必须仍可读取。
func TestUpdaterFailuresKeepOldPackage(t *testing.T) {
	cases := []struct {
		name   string
		modify func(s *scenario, f *scriptedFetcher) BlobFetcher
		target func(s *scenario) []byte
		delta  func(s *scenario) []byte
		want   error
	}{
		{
			name: "截断下载不完整",
			modify: func(s *scenario, f *scriptedFetcher) BlobFetcher {
				// 找到一个变更块，只给 3 字节。
				sha := s.m2.Files[0].SHA256
				for _, e := range s.d12.RequiredBlobs() {
					sha = e.SHA256
					break
				}
				f.truncateSHA = map[Fingerprint]int{sha: 3}
				return f
			},
			target: func(s *scenario) []byte { return s.raw2 },
			delta:  func(s *scenario) []byte { return s.rawD12 },
			want:   ErrIncompleteDownload,
		},
		{
			name: "同长度内容损坏",
			modify: func(s *scenario, f *scriptedFetcher) BlobFetcher {
				sha := s.d12.RequiredBlobs()[0].SHA256
				f.corruptSHA = map[Fingerprint]bool{sha: true}
				return f
			},
			target: func(s *scenario) []byte { return s.raw2 },
			delta:  func(s *scenario) []byte { return s.rawD12 },
			want:   ErrBadHash,
		},
		{
			name: "服务端缺块",
			modify: func(s *scenario, f *scriptedFetcher) BlobFetcher {
				f.inner.Blobs = map[Fingerprint][]byte{} // 所有块都没有
				return f
			},
			target: func(s *scenario) []byte { return s.raw2 },
			delta:  func(s *scenario) []byte { return s.rawD12 },
			want:   ErrBlobNotFound,
		},
		{
			name:   "目标清单签名错误公钥",
			modify: func(s *scenario, f *scriptedFetcher) BlobFetcher { return f },
			target: func(s *scenario) []byte { return s.raw2 },
			delta:  func(s *scenario) []byte { return s.rawD12 },
			want:   ErrBadSignature,
		},
		{
			name:   "增量清单与目标不绑定",
			modify: func(s *scenario, f *scriptedFetcher) BlobFetcher { return f },
			target: func(s *scenario) []byte { return s.raw2 },
			delta:  func(s *scenario) []byte { return s.rawD13 }, // d13 绑定 m3，却拿 m2 当目标
			want:   ErrDeltaBinding,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newScenario(t)
			scripted := &scriptedFetcher{inner: NewMemoryFetcher(s.v2Blobs())}
			fetcher := tc.modify(s, scripted)
			pub := s.pub
			if tc.name == "目标清单签名错误公钥" {
				pub, _ = testKeyPair(t) // 钉扎了错误公钥
			}
			u := &Updater{Store: s.store, Pub: pub, Fetch: fetcher}
			_, err := u.Update(context.Background(), tc.target(s), tc.delta(s))
			if err == nil {
				t.Fatal("预期升级失败，实为成功")
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("错误应 wraps %v，实为 %v", tc.want, err)
			}
			// 核心断言：旧包未被替换。
			if got := s.currentVersion(); got != "1.0.0" {
				t.Fatalf("失败后当前版本必须仍是 1.0.0，实为 %s", got)
			}
			cur, ptr, err := s.store.CurrentManifest()
			if err != nil {
				t.Fatal(err)
			}
			if cur.Version != "1.0.0" {
				t.Fatalf("当前清单仍是 v1，实为 %s", cur.Version)
			}
			b, err := os.ReadFile(filepath.Join(ptr.PkgDir, "assets/js/a.js"))
			if err != nil {
				t.Fatalf("旧包资源应仍可读: %v", err)
			}
			if string(b) != "a-content-v1" {
				t.Fatalf("旧包内容被破坏: %q", string(b))
			}
			// 暂存目录应已清理（pkgs 下不应残留 .stage-*）。
			entries, _ := os.ReadDir(filepath.Join(s.root, "client-store", "pkgs"))
			for _, e := range entries {
				if len(e.Name()) > 6 && e.Name()[:6] == ".stage" {
					t.Fatalf("失败后残留暂存目录: %s", e.Name())
				}
			}
		})
	}
}

// TestCrossVersionJumpOnlyFetchesOnce 验证用户从 v1 直接跳 v3（跨过 v2）：
// 一次 Update、只拉 v1->v3 指纹对账出的最终块集合；v2 中间块绝不下载。
func TestCrossVersionJumpOnlyFetchesOnce(t *testing.T) {
	s := newScenario(t)
	counter := &CountingFetcher{Inner: NewMemoryFetcher(s.v3Blobs())}
	u := s.newUpdater(counter)

	rep, err := u.Update(context.Background(), s.raw3, s.rawD13)
	if err != nil {
		t.Fatalf("跨版本升级失败: %v", err)
	}
	if !rep.Committed || rep.ToVersion != "1.2.0" {
		t.Fatalf("应直接提交 v3: %+v", rep)
	}
	want := s.d13.RequiredBlobs()
	if counter.Calls != len(want) {
		t.Fatalf("跳两级应只发起 %d 次块请求，实为 %d", len(want), counter.Calls)
	}
	wantSHA := map[Fingerprint]bool{}
	for _, e := range want {
		wantSHA[e.SHA256] = true
	}
	gotSHA := map[Fingerprint]bool{}
	for _, ref := range counter.Refs {
		gotSHA[ref.SHA256] = true
	}
	if len(gotSHA) != len(wantSHA) {
		t.Fatalf("请求块集合与对账集合大小不符: got=%d want=%d", len(gotSHA), len(wantSHA))
	}
	for sha := range wantSHA {
		if !gotSHA[sha] {
			t.Errorf("缺少应下载块 %s", sha)
		}
	}
	// v2 中间态内容的指纹不应出现在请求中（a.js 的 v2 版本已被 v3 折叠）。
	intermediateSHA := FingerprintOf([]byte("a-content-v2-intermediate"))
	if gotSHA[intermediateSHA] {
		t.Fatal("跨版本跳级不应下载 v2 中间块")
	}
	if s.currentVersion() != "1.2.0" {
		t.Fatalf("当前版本应为 1.2.0，实为 %s", s.currentVersion())
	}
	// 提交后的 v3 树校验全过，且 a.js 是最终内容。
	cur, ptr, err := s.store.CurrentManifest()
	if err != nil {
		t.Fatal(err)
	}
	if !AllDirsOK(VerifyPackage(ptr.PkgDir, cur)) {
		t.Fatal("v3 包分目录校验失败")
	}
	b, _ := os.ReadFile(filepath.Join(ptr.PkgDir, "assets/js/a.js"))
	if string(b) != "a-content-v3-final" {
		t.Fatalf("a.js 应为 v3 最终内容: %q", string(b))
	}
}

// TestChainedDeltasMergeThenUpdate 模拟客户端只拿到两条链式增量清单，
// 先用 MergeDeltas 折叠成 v1->v3 计划，再以签名目标 m3 为权威完成升级。
func TestChainedDeltasMergeThenUpdate(t *testing.T) {
	s := newScenario(t)
	rawD12 := mustJSON(t, s.d12)
	d23 := BuildDelta(s.m2, s.m3)
	if err := d23.Sign("k", s.priv); err != nil {
		t.Fatal(err)
	}
	rawD23 := mustJSON(t, d23)
	_ = rawD12

	merged, err := MergeDeltas(s.d12, d23)
	if err != nil {
		t.Fatal(err)
	}
	if !ChangesEqual(merged.Changes, s.d13.Changes) {
		t.Fatal("链式合并必须等于直接跨版本增量")
	}
	// Updater 只接受签名清单；这里直接用目标签名清单 + 本地对账（不传 delta），
	// 证明「本地指纹对账」本身就是跨版本合并，不依赖服务端累计包。
	counter := &CountingFetcher{Inner: NewMemoryFetcher(s.v3Blobs())}
	u := s.newUpdater(counter)
	rep, err := u.Update(context.Background(), s.raw3, nil)
	if err != nil {
		t.Fatalf("无增量清单、纯本地对账升级失败: %v", err)
	}
	if !rep.Committed {
		t.Fatal("应提交成功")
	}
	if counter.Calls != len(s.d13.RequiredBlobs()) {
		t.Fatalf("纯对账下载块数错误: %d vs %d", counter.Calls, len(s.d13.RequiredBlobs()))
	}
	_ = rawD23
}

// TestOpenStoreCleansStaging 验证打开存储会清理崩溃残留暂存目录。
func TestOpenStoreCleansStaging(t *testing.T) {
	root := t.TempDir()
	if _, err := OpenStore(root); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(root, "pkgs", ".stage-deadbeef")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, "x"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	s2, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("残留暂存目录应被清理，stat err=%v", err)
	}
	st, err := s2.State()
	if err != nil || st.Current != nil {
		t.Fatalf("空存储状态应为空: %+v err=%v", st, err)
	}
}
