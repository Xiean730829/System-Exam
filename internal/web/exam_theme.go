package web

import "strings"

type examTheme struct {
	Class string
	Mark  string
}

func examThemeFor(title string) examTheme {
	title = strings.ToUpper(title)
	switch {
	case strings.Contains(title, "CET"), strings.Contains(title, "大学英语"), strings.Contains(title, "英语四"), strings.Contains(title, "英语六"):
		return examTheme{"cet", "CET"}
	case strings.Contains(title, "NCRE"), strings.Contains(title, "计算机等级"):
		return examTheme{"ncre", "NCRE"}
	case strings.Contains(title, "软件设计师"), strings.Contains(title, "软考"):
		return examTheme{"software", "软考"}
	case strings.Contains(title, "普通话"):
		return examTheme{"mandarin", "PSC"}
	case strings.Contains(title, "建造师"):
		return examTheme{"build", "建造师"}
	case strings.Contains(title, "计算机"), strings.Contains(title, "信息检索"):
		return examTheme{"computing", "IT"}
	case strings.Contains(title, "数学"):
		return examTheme{"math", "MATH"}
	default:
		return examTheme{"general", "考务"}
	}
}
