package contest

import "testing"

func TestParseCampus(t *testing.T) {
	body := []byte(`<ul><li><div class="time3">2026-11-18</div><a href="../info/1.htm" title="关于举办竞赛校内选拔赛的通知">截断...</a></li><li><div class="time3">2026-11-18</div><a href="../info/1.htm" title="关于举办竞赛校内选拔赛的通知">重复</a></li><li><div class="time3">2026-11-19</div><a href="/result" title="竞赛获奖名单公示">结果</a></li></ul>`)
	got := ParseCampus(body)
	if len(got) != 1 {
		t.Fatalf("got %#v", got)
	}
	e := got[0]
	if e.Title != "关于举办竞赛校内选拔赛的通知" || e.URL != "https://cxcyc.hfut.edu.cn/info/1.htm" || e.Published != "2026-11-18" || e.Source != "hfut" {
		t.Fatalf("event: %#v", e)
	}
}

func TestParseCCSP(t *testing.T) {
	body := []byte(`<div class="item"><a href="/ccsp/tzgg/1.shtml" class="name ellipsis" title="2026&#32;CCF&#32;CCSP竞赛开启报名">报名</a><div class="summary"><a href="/ccsp/tzgg/1.shtml">报名时间为2026年9月9日-10月11日。</a></div><div class="time">2026-09-09</div></div><div class="item"><a href="/ccsp/tzgg/2.shtml" class="name ellipsis" title="CCSP竞赛获奖名单公示">公示</a><div class="time">2026-10-20</div></div>`)
	got := ParseCCSP(body)
	if len(got) != 1 {
		t.Fatalf("got %#v", got)
	}
	e := got[0]
	if e.Title != "2026 CCF CCSP竞赛开启报名" || e.Deadline != "2026-10-11" || e.Published != "2026-09-09" || e.URL != "https://www.ccf.org.cn/ccsp/tzgg/1.shtml" || e.Source != "ccsp" {
		t.Fatalf("event: %#v", e)
	}
	for _, tc := range []struct{ s, want string }{{"报名截止时间为2022年11月28日。", "2022-11-28"}, {"竞赛时间为2026年10月11日。", ""}, {"报名时间为2026年9月9日-2026年2月30日。", ""}} {
		if got := ccspDeadline(tc.s); got != tc.want {
			t.Errorf("%q: %q", tc.s, got)
		}
	}
}
