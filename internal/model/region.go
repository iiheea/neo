package model

// Direct port of Neo.Core/Core/NodeGrouper.cs. These are name labels, never
// measured exits. Long words take precedence over ambiguous two-letter codes.
import (
	"strings"
	"unicode"
)

type regionDef struct {
	code, name            string
	phrases, words, codes []string
}

var regionDefs = []regionDef{
	{"hk", "香港", []string{"香港", "hong kong", "hongkong"}, nil, []string{"hk"}},
	{"jp", "日本", []string{"日本", "东京", "大阪"}, []string{"japan", "tokyo", "osaka"}, []string{"jp"}},
	{"sg", "新加坡", []string{"新加坡", "狮城"}, []string{"singapore"}, []string{"sg"}},
	{"us", "美国", []string{"美国", "圣何塞", "达拉斯", "洛杉矶", "西雅图", "芝加哥", "纽约", "united states", "los angeles", "san jose", "new york"}, []string{"usa", "america", "dallas"}, []string{"us"}},
	{"kr", "韩国", []string{"韩国", "首尔"}, []string{"korea", "seoul"}, []string{"kr"}},
	{"gb", "英国", []string{"英国", "伦敦", "united kingdom", "great britain"}, []string{"britain", "england"}, []string{"uk", "gb"}},
	{"de", "德国", []string{"德国", "法兰克福"}, []string{"germany", "frankfurt"}, []string{"de"}},
	{"nl", "荷兰", []string{"荷兰"}, []string{"netherlands", "amsterdam"}, []string{"nl"}},
	{"au", "澳大利亚", []string{"澳大利亚", "悉尼"}, []string{"australia", "sydney"}, []string{"au"}},
	{"tw", "台湾", []string{"台湾", "台北"}, []string{"taiwan", "taipei"}, []string{"tw"}},
	{"ca", "加拿大", []string{"加拿大", "多伦多"}, []string{"canada", "toronto"}, []string{"ca"}},
	{"fr", "法国", []string{"法国", "巴黎"}, []string{"france", "paris"}, []string{"fr"}},
	{"ru", "俄罗斯", []string{"俄罗斯", "莫斯科"}, []string{"russia", "moscow"}, []string{"ru"}},
	{"in", "印度", []string{"印度"}, []string{"india", "mumbai", "delhi"}, []string{"in"}},
	{"tr", "土耳其", []string{"土耳其"}, []string{"turkey", "istanbul"}, []string{"tr"}},
}

func NormalizeCountry(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if len(v) != 2 || v[0] < 'a' || v[0] > 'z' || v[1] < 'a' || v[1] > 'z' || v == "xx" || v == "zz" {
		return ""
	}
	if v == "uk" {
		return "gb"
	}
	return v
}
func nameFlag(name string) string {
	var prev rune
	flag := ""
	for _, r := range name {
		if r < 0x1F1E6 || r > 0x1F1FF {
			prev = 0
			continue
		}
		if prev == 0 {
			prev = r
			continue
		}
		code := NormalizeCountry(string([]rune{'a' + prev - 0x1F1E6, 'a' + r - 0x1F1E6}))
		if flag != "" && flag != code {
			return ""
		}
		flag = code
		prev = 0
	}
	return flag
}
func NameRegion(name string) string {
	n := strings.ToLower(name)
	if n == "" {
		return "other"
	}
	if flag := nameFlag(name); flag != "" {
		return flag
	}
	spaced := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return ' '
	}, n)
	padded := " " + strings.Join(strings.Fields(spaced), " ") + " "
	for _, d := range regionDefs {
		for _, phrase := range d.phrases {
			if phrase[0] < 128 {
				if strings.Contains(padded, " "+phrase+" ") {
					return d.code
				}
			} else if strings.Contains(n, phrase) {
				return d.code
			}
		}
	}
	tokens := map[string]bool{}
	for _, t := range strings.FieldsFunc(n, func(r rune) bool { return !(r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r))) }) {
		tokens[t] = true
	}
	for _, d := range regionDefs {
		for _, w := range d.words {
			if tokens[w] {
				return d.code
			}
		}
	}
	for _, d := range regionDefs {
		for _, code := range d.codes {
			if tokens[code] {
				return d.code
			}
		}
	}
	return "other"
}
func RegionDisplay(code string) string {
	for _, d := range regionDefs {
		if d.code == code {
			return d.name
		}
	}
	return "其他地区"
}
