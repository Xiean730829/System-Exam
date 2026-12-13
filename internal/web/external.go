package web

import (
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/Xiean730829/System-Exam/internal/store"
	"github.com/Xiean730829/System-Exam/internal/urlguard"
)

type officialExam struct {
	ID, Title, Organizer, Category, Summary, Theme string
	Signup, Guide                                  string
}

var officialExams = []officialExam{
	{"cet", "全国大学英语四、六级考试", "教育部教育考试院", "语言", "先向所在学校确认报考资格和报名安排。", "cet",
		"https://www.neea.edu.cn/html1/folder/19092/1630-1.htm", "https://cet.neea.edu.cn/"},
	{"ncre", "全国计算机等级考试", "教育部教育考试院", "计算机", "按省级承办机构公告选择考区、考点和科目。", "ncre",
		"https://ncre-bm.neea.cn/", "https://ncre.neea.edu.cn/"},
	{"psc", "国家普通话水平测试", "国家普通话水平测试网", "语言", "查看测试站点公告，确认面向学生或社会考生的批次。", "mandarin",
		"https://bm.cltt.org/", "https://www.cltt.org/"},
	{"software", "计算机软件资格考试（软考）", "中国计算机技术职业资格网", "计算机", "以所在地考试机构公布的资格、科目和审核安排为准。", "software",
		"https://bm.ruankao.org.cn/sign/welcome", "https://www.ruankao.org.cn/"},
	{"builder", "一级建造师职业资格考试", "中国人事考试网", "职业资格", "先核对学历、专业和相关工作年限，再选择考区。", "build",
		"https://zg.cpta.com.cn/examfront/", "https://www.cpta.com.cn/"},
}

var officialRegions = []string{"北京", "天津", "河北", "山西", "内蒙古", "辽宁", "吉林", "黑龙江", "上海", "江苏",
	"浙江", "安徽", "福建", "江西", "山东", "河南", "湖北", "湖南", "广东", "广西", "海南", "重庆", "四川",
	"贵州", "云南", "西藏", "陕西", "甘肃", "青海", "宁夏", "新疆"}

func officialRegion(raw string) string {
	if slices.Contains(officialRegions, raw) {
		return raw
	}
	return ""
}

func (s *Server) external(w http.ResponseWriter, r *http.Request, u store.User) {
	category := r.URL.Query().Get("category")
	if category != "语言" && category != "计算机" && category != "职业资格" {
		category = ""
	}
	search := trim(r.URL.Query().Get("q"), 90)
	list := make([]officialExam, 0, len(officialExams))
	for _, exam := range officialExams {
		if category != "" && category != exam.Category {
			continue
		}
		if search == "" || strings.Contains(strings.ToLower(exam.Title+" "+exam.ID), strings.ToLower(search)) {
			list = append(list, exam)
		}
	}
	s.view(w, r, "external", Data{Title: "其他考试", View: "external", User: u, Search: search, State: category, Region: officialRegion(r.URL.Query().Get("region")), Regions: officialRegions, OfficialExams: list}, 0)
}

func (s *Server) officialDestination(w http.ResponseWriter, r *http.Request, u store.User) {
	id, action := r.PathValue("exam"), r.PathValue("action")
	if action != "signup" && action != "guide" {
		s.fail(w, r, u, http.StatusNotFound, "未收录该官网入口。")
		return
	}
	for _, exam := range officialExams {
		if exam.ID != id {
			continue
		}
		destination, label := exam.Signup, "进入报名入口"
		if action == "guide" {
			destination, label = exam.Guide, "查看官方公告"
		}
		target, err := url.Parse(destination)
		if err != nil || target.Scheme != "https" || !urlguard.Authority(target) || target.Port() != "" {
			s.fail(w, r, u, http.StatusServiceUnavailable, "此官网入口暂不可用。")
			return
		}
		w.Header().Set("Referrer-Policy", "no-referrer")
		d := Data{Title: "前往考试官网", View: "external", User: u, Region: officialRegion(r.URL.Query().Get("region")), Official: exam, Destination: target.String(), DestinationHost: target.Hostname(), DestinationLabel: label}
		s.view(w, r, "external-confirm", d, 0)
		return
	}
	s.fail(w, r, u, http.StatusNotFound, "未收录该官网入口。")
}
