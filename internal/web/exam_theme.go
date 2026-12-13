package web

import "strings"

func examThemeFor(title string) string {
	title = strings.ToLower(title)
	switch {
	case strings.Contains(title, "四、六级"), strings.Contains(title, "四级"), strings.Contains(title, "六级"), strings.Contains(title, "cet"):
		return "cet"
	case strings.Contains(title, "计算机等级"), strings.Contains(title, "ncre"):
		return "ncre"
	case strings.Contains(title, "软考"), strings.Contains(title, "软件"):
		return "software"
	case strings.Contains(title, "普通话"), strings.Contains(title, "psc"):
		return "mandarin"
	case strings.Contains(title, "建造"), strings.Contains(title, "建筑"):
		return "build"
	case strings.Contains(title, "检索"), strings.Contains(title, "数据"):
		return "research"
	case strings.Contains(title, "计算机"), strings.Contains(title, "网络"), strings.Contains(title, "编程"):
		return "computing"
	case strings.Contains(title, "数学"):
		return "math"
	case strings.Contains(title, "英语"), strings.Contains(title, "语言"):
		return "english"
	default:
		return "general"
	}
}
