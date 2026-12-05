package degrade

import (
	"testing"

	"gomobile/internal/model"
	"gomobile/internal/perm"
)

func TestDefaultPlanOrder(t *testing.T) {
	plan := DefaultLocationPlan()
	seq, err := plan.Order()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"arrival-alert", // 外围：依赖 geo-fence 与核心，最先降
		"location-share",
		"nearby-recommend",
		"weather-card",
		"geo-fence", // 服务层：外围清空后才轮到
		"nearby-search",
		"location-core", // 核心：最后降
	}
	if len(seq) != len(want) {
		t.Fatalf("序列长度不对：%v", seq)
	}
	for i := range want {
		if seq[i] != want[i] {
			t.Fatalf("第 %d 步应为 %s，实为 %s；完整序列 %v", i, want[i], seq[i], seq)
		}
	}
	if err := plan.Validate(seq); err != nil {
		t.Fatalf("生成的序列必须通过偏序校验：%v", err)
	}
}

func TestRestoreIsReverseOfDegrade(t *testing.T) {
	m := perm.New()
	d, err := Bind(m, DefaultLocationPlan())
	if err != nil {
		t.Fatal(err)
	}
	down, up := d.DownSeq(), d.UpSeq()
	if len(down) != len(up) {
		t.Fatal("降级与恢复序列长度应一致")
	}
	for i := range down {
		if down[i] != up[len(up)-1-i] {
			t.Fatal("恢复序列必须是降级序列的严格逆序")
		}
	}
}

// TestBindDegradeOnRevoke 端到端：撤销 -> 按序降级 -> 绿点（location-core）最后灭；
// 重新授权 -> 逆序恢复 -> 核心最先回来。
func TestBindDegradeOnRevoke(t *testing.T) {
	m := perm.New()
	plan := DefaultLocationPlan()
	d, err := Bind(m, plan)
	if err != nil {
		t.Fatal(err)
	}
	var steps []Step
	d.OnStep(func(s Step) { steps = append(steps, s) })

	// 绑定时权限未知，不应有任何动作。
	if len(steps) != 0 {
		t.Fatalf("未知态不应触发降级，收到 %v", steps)
	}
	if !d.Active("location-core") {
		t.Fatal("降级前核心功能应可用")
	}

	m.Set(Location, model.Granted)
	if len(steps) != 0 {
		t.Fatal("授权不应触发步骤，功能本就处于可用态")
	}

	m.Set(Location, model.Denied)
	if len(steps) != len(d.DownSeq()) {
		t.Fatalf("撤销应走完整个降级序列，收到 %d 步", len(steps))
	}
	for i, s := range steps {
		if !s.Down || s.Feature != d.DownSeq()[i] {
			t.Fatalf("第 %d 步降级不对：%+v", i, s)
		}
	}
	if d.Active("location-core") || d.Active("weather-card") {
		t.Fatal("降级完成后所有功能都应不可用")
	}
	// 绿点对应的核心功能必须是最后一个被关掉的。
	if steps[len(steps)-1].Feature != "location-core" {
		t.Fatal("核心功能必须最后降级，避免被外围连坐")
	}

	m.Set(Location, model.Granted)
	up := d.UpSeq()
	if len(steps) != len(d.DownSeq())+len(up) {
		t.Fatalf("恢复应再走 %d 步，实为 %d", len(up), len(steps)-len(d.DownSeq()))
	}
	for i, name := range up {
		s := steps[len(d.DownSeq())+i]
		if s.Down || s.Feature != name {
			t.Fatalf("恢复第 %d 步不对：%+v，应为 %s", i, s, name)
		}
	}
	if !d.Active("location-core") {
		t.Fatal("恢复后核心功能应重新可用")
	}
}

// TestReplayWhenAlreadyDenied 模拟用户在系统设置撤销后才回到应用：
// 订阅回放即降级，绿点在绑定当下就被纠正，无需等下一次变更，也不轮询。
func TestReplayWhenAlreadyDenied(t *testing.T) {
	m := perm.New()
	m.Set(Location, model.Denied)
	d, err := Bind(m, DefaultLocationPlan())
	if err != nil {
		t.Fatal(err)
	}
	down := 0
	d.OnStep(func(s Step) {
		if s.Down {
			down++
		}
	})
	// OnStep 在 Bind 之后注册，回放已经发生，直接查状态。
	if d.Active("location-core") {
		t.Fatal("绑定已撤销的权限，回放后核心功能应已降级")
	}
	if down != 0 {
		t.Fatal("回放发生在注册回调之前，回调不应补放历史步骤")
	}
}

func TestRestrictedAlsoDegrades(t *testing.T) {
	m := perm.New()
	d, err := Bind(m, DefaultLocationPlan())
	if err != nil {
		t.Fatal(err)
	}
	m.Set(Location, model.Restricted)
	if d.Active("location-core") {
		t.Fatal("Restricted（如系统级限制）同样必须降级")
	}
}

func TestCycleRejected(t *testing.T) {
	p := NewPlan(Location)
	must := func(f Feature) {
		if err := p.Add(f); err != nil {
			t.Fatal(err)
		}
	}
	must(Feature{Name: "a", Tier: TierCore})
	must(Feature{Name: "b", Tier: TierService, Deps: []string{"a"}})
	// 白盒构造环：让 a 反过来依赖 b。
	p.feats["a"].Deps = []string{"b"}
	if _, err := p.Order(); err != model.ErrCycle {
		t.Fatalf("依赖成环应返回 ErrCycle，实为 %v", err)
	}
	m := perm.New()
	if _, err := Bind(m, p); err != model.ErrCycle {
		t.Fatalf("绑定成环计划应失败，实为 %v", err)
	}
}

func TestAddValidation(t *testing.T) {
	p := NewPlan(Location)
	if err := p.Add(Feature{Name: "", Tier: TierCore}); err == nil {
		t.Fatal("空功能名应报错")
	}
	if err := p.Add(Feature{Name: "x", Tier: -1}); err == nil {
		t.Fatal("负层级应报错")
	}
	if err := p.Add(Feature{Name: "x", Tier: TierCore}); err != nil {
		t.Fatal(err)
	}
	if err := p.Add(Feature{Name: "x", Tier: TierPeriph}); err == nil {
		t.Fatal("重复登记应报错")
	}
	if err := p.Add(Feature{Name: "y", Deps: []string{"ghost"}}); err == nil {
		t.Fatal("依赖未登记功能应报错")
	}
	if err := p.Add(Feature{Name: "z", Deps: []string{"z"}}); err == nil {
		t.Fatal("依赖自身应报错")
	}
}

// TestValidateCatchesBadSequence 证明偏序是硬约束：外围优先不能违反依赖关系。
func TestValidateCatchesBadSequence(t *testing.T) {
	plan := DefaultLocationPlan()
	good, err := plan.Order()
	if err != nil {
		t.Fatal(err)
	}
	bad := append([]string(nil), good...)
	// 把核心挪到最前面，违反「依赖方先降级」的偏序。
	bad = append([]string{"location-core"}, bad[:len(bad)-1]...)
	if err := plan.Validate(bad); err == nil {
		t.Fatal("核心先于依赖它的服务降级，必须被偏序校验拒绝")
	}
	short := good[:len(good)-1]
	if err := plan.Validate(short); err == nil {
		t.Fatal("缺功能的序列应被拒绝")
	}
}

// TestTierTieBreak 同层级按名字确定排序，层级只在不违反偏序时起作用。
func TestTierTieBreak(t *testing.T) {
	p := NewPlan(Location)
	must := func(f Feature) {
		if err := p.Add(f); err != nil {
			t.Fatal(err)
		}
	}
	must(Feature{Name: "core", Tier: TierCore})
	must(Feature{Name: "zeta", Tier: TierPeriph, Deps: []string{"core"}})
	must(Feature{Name: "alpha", Tier: TierPeriph, Deps: []string{"core"}})
	seq, err := p.Order()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"alpha", "zeta", "core"}
	for i := range want {
		if seq[i] != want[i] {
			t.Fatalf("同层级应按名字序、核心垫底，实为 %v", seq)
		}
	}
}
