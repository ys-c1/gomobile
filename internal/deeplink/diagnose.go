package deeplink

// Landing 是用户点开深链后落到登录页的三条故障分支。
type Landing int

const (
	// LandingNone 未落到登录页（白名单内或已登录可直接进目标页）。
	LandingNone Landing = iota
	// LandingNotLogin 未登录：根本没有登录态，需先走授权。
	LandingNotLogin
	// LandingOutsideWhitelist 白名单外：目标路径不在公开白名单，且当前无登录态。
	LandingOutsideWhitelist
	// LandingParamLost 登录后丢参数：回跳只带首页地址，原始深链参数丢失。
	LandingParamLost
)

// String 便于日志与投诉归类统计。
func (l Landing) String() string {
	switch l {
	case LandingNotLogin:
		return "not_login"
	case LandingOutsideWhitelist:
		return "outside_whitelist"
	case LandingParamLost:
		return "param_lost"
	}
	return "none"
}

// Diagnose 归类一次“点开链接停在登录页”的故障。
//
// 参数：
//   - loggedIn：点击时是否已有登录态。
//   - publicWhitelist：公开白名单路径前缀，复用 Link.NeedLogin 的判定。
//   - returnedHomeOnly：登录回跳后是否只拿到首页地址（即原始深链参数丢失）。
//
// 故障树三条分支互斥，判定顺序：
//  1. 回跳丢参（returnedHomeOnly）——与登录态无关，回跳只带首页地址即归此支；
//  2. 白名单外——未登录且目标路径不在公开白名单；
//  3. 未登录——白名单内但当前没有登录态。
func (l *Link) Diagnose(loggedIn bool, publicWhitelist []string, returnedHomeOnly bool) Landing {
	if returnedHomeOnly {
		return LandingParamLost
	}
	if loggedIn {
		// 有登录态、回跳又完整，不该停在登录页。
		return LandingNone
	}
	if l.NeedLogin(publicWhitelist) {
		return LandingOutsideWhitelist
	}
	return LandingNotLogin
}

// Tally 把一批投诉的归类结果统计成各分支占比。
func Tally(landings []Landing) map[Landing]int {
	m := map[Landing]int{}
	for _, x := range landings {
		m[x]++
	}
	return m
}
