package imdex

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// JD 匹配把招聘岗位描述逐条对照自己的面试文档库，输出"硬命中 / 缺口"矩阵。
//
// 刻意不写第二套相似度：要求项拆成词元后直接走 SearchFormat，用的就是
// 检索器那套 bigram 覆盖率 + 标题加权打分。这样 JD 里写"分布式事务"、
// 笔记里写"事务"也能对上，不会出现"明明搜得到却判成缺口"。

// JDVerdict 是单条要求的判定。
type JDVerdict string

const (
	JDHard JDVerdict = "硬命中"
	JDWeak JDVerdict = "弱命中"
	JDGap  JDVerdict = "缺口"
)

// JDItem 是一条岗位要求及其匹配结果。
type JDItem struct {
	Requirement string    // 原始要求文本
	Verdict     JDVerdict // 硬命中 / 弱命中 / 缺口
	Score       float64   // 最佳证据的打分
	Coverage    float64   // 词元覆盖率
	Hit         *Hit      // 最佳证据，没有命中时为 nil
	Missing     []string  // 最佳证据里没出现的关键词
	Absent      []string  // 整个语料里都没有的关键词
}

// JDReport 是一次 JD 匹配的整体结果。
type JDReport struct {
	Items []JDItem
	Hard  int
	Weak  int
	Gap   int
}

// jdFiller 是 JD 里的套话。它们出现在几乎所有岗位里，进索引只会把
// "负责开发"这种噪声当成技术关键词，所以拆词前先剔掉。
var jdFiller = []string{
	"负责", "参与", "熟悉", "掌握", "具备", "精通", "了解", "熟练", "使用", "能够",
	"具有", "拥有", "优先", "以上", "相关", "工作", "经验", "能力", "良好", "至少",
	"本科", "学历", "团队", "沟通", "协作", "完成", "设计", "开发", "维护", "优化",
	"推动", "支持", "保证", "独立", "较强", "优秀", "加分", "经历", "项目", "业务",
	"岗位", "职位", "职责", "要求", "任职", "以及", "并且", "同时", "其中", "包括",
	"其他", "各类", "各种", "一年", "二年", "三年", "四年", "五年", "年以上",
	"岗位职责", "任职要求", "岗位要求", "职位要求", "优先考虑", "有经验者",
	"语言", "开发与", "者优先", "服务优化",
}

var jdStopGrams = buildJDStopGrams()

func buildJDStopGrams() map[string]bool {
	out := map[string]bool{}
	for _, w := range jdFiller {
		for _, g := range tokenize(w) {
			out[g] = true
		}
	}
	return out
}

// jdStopWords 是英文 JD 里的通用词，同样不应当作技术关键词。
var jdStopWords = map[string]bool{
	"the": true, "and": true, "or": true, "with": true, "for": true, "from": true,
	"have": true, "has": true, "year": true, "years": true, "experience": true,
	"strong": true, "good": true, "team": true, "work": true, "working": true,
	"ability": true, "skills": true, "skill": true, "knowledge": true, "plus": true,
	"nice": true, "must": true, "should": true, "your": true, "you": true, "our": true,
	"will": true, "are": true, "was": true, "that": true, "this": true, "into": true,
}

// jdHeading 是整行都要跳过的段落标题。
var jdHeading = []string{
	"岗位职责", "岗位要求", "职位要求", "任职要求", "工作内容", "加分项", "福利待遇",
	"公司介绍", "关于我们", "工作地点", "投递方式", "我们能提供", "你将获得",
	"responsibilities", "qualifications", "requirements", "about us", "benefits",
	"what you", "who you", "nice to have", "apply",
}

// jdMetaPath 标记"讲岗位本身"的材料：分公司材料、投递作战、岗位拆解包。
//
// 这些文档里原样写着各种 JD，不过滤的话「JD 匹配」就变成拿 JD 搜 JD，
// 每条要求都能命中，矩阵失去意义。它们仍留在普通检索里，只是不当作证据。
var jdMetaPath = []string{
	"分公司材料", "投递作战", "岗位拆解", "公司JD", "人才画像",
	"适配性裁定", "投递决策", "岗位库",
}

func isJDMeta(c Chunk) bool {
	p := strings.ToLower(c.Path)
	for _, s := range jdMetaPath {
		if strings.Contains(p, strings.ToLower(s)) {
			return true
		}
	}
	return false
}

// JDIndex 构造一份不含岗位材料的索引，专供 JD 匹配使用。
//
// 倒排表要重建一次（约 1 秒），但只在启动时做；换来的是证据真正来自
// 自己的技术笔记，而不是从别人写的 JD 里抄回来的句子。
func JDIndex(ix *Index) *Index {
	chunks := make([]Chunk, 0, len(ix.chunks))
	for _, c := range ix.chunks {
		if !isJDMeta(c) {
			chunks = append(chunks, c)
		}
	}
	return NewIndex(chunks)
}

// AnalyzeJD 逐条分析岗位描述。
//
// 拆分按行做：JD 的每一行通常就是一条独立要求。没有换行的整段文本会
// 退化成一条，仍然能给出整体命中情况。
func AnalyzeJD(ix *Index, jd string) JDReport {
	lines := jdLines(jd)
	report := JDReport{Items: make([]JDItem, 0, len(lines))}
	for _, line := range lines {
		item := analyzeJDItem(ix, line)
		report.Items = append(report.Items, item)
		switch item.Verdict {
		case JDHard:
			report.Hard++
		case JDWeak:
			report.Weak++
		case JDGap:
			report.Gap++
		}
	}
	return report
}

// jdLines 把 JD 切成要求行，去掉项目符号和段落标题。
func jdLines(jd string) []string {
	raw := strings.ReplaceAll(jd, "\r\n", "\n")
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		s := strings.TrimSpace(line)
		s = strings.TrimLeft(s, "-*•·—–→▶▪●○ 　\t")
		s = strings.TrimSpace(s)
		// 去掉 1. / (1) / ① 这类序号
		s = trimJDNumber(s)
		if s == "" || runeLen(s) < 4 {
			continue
		}
		lower := strings.ToLower(s)
		skip := false
		for _, h := range jdHeading {
			if strings.HasPrefix(lower, h) && runeLen(s) < 24 {
				skip = true
				break
			}
		}
		if skip || !hasJDWord(s) {
			continue
		}
		out = append(out, s)
		if len(out) >= 40 {
			break
		}
	}
	return out
}

func trimJDNumber(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	if r[0] >= '0' && r[0] <= '9' {
		i := 1
		for i < len(r) && r[i] >= '0' && r[i] <= '9' {
			i++
		}
		if i < len(r) && (r[i] == '.' || r[i] == '、' || r[i] == ')') {
			return strings.TrimSpace(string(r[i+1:]))
		}
	}
	return s
}

func hasJDWord(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// jdKeyword 是一条要求里抽出的可检索关键词。
// Text 用于展示，Terms 是送进倒排表的词元，可能一个关键词对应多个 bigram。
type jdKeyword struct {
	Text  string
	Terms []string
}

// extractJDKeywords 从一行要求里抽出技术关键词。
func extractJDKeywords(ix *Index, line string) (keywords []jdKeyword, absent []string) {
	seen := map[string]bool{}
	add := func(text string, terms []string) {
		text = strings.TrimSpace(text)
		if text == "" || seen[text] {
			return
		}
		seen[text] = true
		keywords = append(keywords, jdKeyword{Text: text, Terms: terms})
	}

	// 中文连续段整体当一个关键词，内部 bigram 用于检索。
	var han []rune
	flushHan := func() {
		if len(han) >= 2 {
			terms := jdHanTerms(string(han))
			if len(terms) > 0 {
				add(string(han), terms)
			}
		}
		han = han[:0]
	}
	for _, r := range line {
		if unicode.Is(unicode.Han, r) {
			han = append(han, r)
			continue
		}
		flushHan()
	}
	flushHan()

	// 英文/数字词单独抽，c++ 之类先归一化。
	for _, w := range jdWords(line) {
		if _, stop := jdStopWords[w]; stop || len(w) < 2 {
			continue
		}
		// 语料里没有的词也要留着：缺口报告要告诉用户"这项在笔记里没记录"。
		add(w, []string{w})
	}

	// 按 DF 排序：越罕见越可能是真正的技术点，也越适合当证据。
	sort.SliceStable(keywords, func(i, j int) bool {
		return jdDF(ix, keywords[i].Terms) < jdDF(ix, keywords[j].Terms)
	})
	if len(keywords) > 12 {
		keywords = keywords[:12]
	}

	for _, k := range keywords {
		if !inJDIndex(ix, k.Terms...) {
			absent = append(absent, k.Text)
		}
	}
	return keywords, absent
}

// jdHanTerms 把一段中文转成可检索的 bigram，剔除套话和满语料都是的噪声词。
func jdHanTerms(run string) []string {
	var out []string
	for _, g := range tokenize(run) {
		if jdStopGrams[g] {
			continue
		}
		out = append(out, g)
	}
	return out
}

// jdWords 抽出 ASCII 单词，并做少量常见写法归一化。
func jdWords(line string) []string {
	var out []string
	var buf []rune
	flush := func() {
		w := strings.Trim(string(buf), ".#/+-")
		buf = buf[:0]
		switch w {
		case "c++":
			w = "cpp"
		case "c#":
			w = "csharp"
		}
		if w != "" {
			out = append(out, w)
		}
	}
	for _, r := range strings.ToLower(line) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '+' || r == '#' || r == '.' {
			buf = append(buf, r)
			continue
		}
		flush()
	}
	flush()
	return out
}

func inJDIndex(ix *Index, terms ...string) bool {
	for _, t := range terms {
		if len(ix.grams[t]) > 0 {
			return true
		}
	}
	return false
}

// jdDF 估算关键词在语料里的文档频率，用于排序和过滤噪声。
func jdDF(ix *Index, terms []string) int {
	n := 0
	for _, t := range terms {
		n += len(ix.grams[t])
	}
	if len(terms) == 0 {
		return 0
	}
	return n / len(terms)
}

func analyzeJDItem(ix *Index, line string) JDItem {
	item := JDItem{Requirement: line}
	keywords, absent := extractJDKeywords(ix, line)
	item.Absent = absent

	var terms []string
	for _, k := range keywords {
		for _, t := range k.Terms {
			// 覆盖率用 DF 过高的词元会把所有结果都拉满，丢掉。
			// 语料太小时不做这个过滤，否则唯一有效的词会被当成噪声。
			if ix.total > 20 && float64(len(ix.grams[t])) > float64(ix.total)*0.6 {
				continue
			}
			if len(ix.grams[t]) > 0 {
				terms = append(terms, t)
			}
		}
	}
	terms = dedup(terms)
	if len(terms) == 0 {
		item.Verdict = JDGap
		return item
	}

	// 直接复用检索器打分；多取几条是为了在去重后的候选里挑最聚焦的。
	hits := ix.Search(strings.Join(terms, " "), 5)
	if len(hits) == 0 {
		item.Verdict = JDGap
		return item
	}
	best := hits[0]
	item.Hit = &best
	item.Score = best.Score
	item.Coverage = float64(best.Terms) / float64(len(terms))

	lower := strings.ToLower(best.Chunk.Section + "\n" + best.Chunk.Body)
	for _, k := range keywords {
		hit := false
		for _, t := range k.Terms {
			if strings.Contains(lower, t) {
				hit = true
				break
			}
		}
		if !hit && !containsString(item.Absent, k.Text) {
			item.Missing = append(item.Missing, k.Text)
		}
	}

	switch {
	case item.Coverage >= 0.6 && best.Score >= 0.45:
		item.Verdict = JDHard
	case item.Coverage >= 0.25 || best.Score >= 0.25:
		item.Verdict = JDWeak
	default:
		item.Verdict = JDGap
	}
	return item
}

func containsString(in []string, s string) bool {
	for _, v := range in {
		if v == s {
			return true
		}
	}
	return false
}

// Markdown 输出矩阵，CLI / MCP / GUI 共用一份文案。
func (r JDReport) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "JD 匹配：%d 条要求 · 硬命中 %d · 弱命中 %d · 缺口 %d\n\n",
		len(r.Items), r.Hard, r.Weak, r.Gap)
	b.WriteString("| # | 判定 | 岗位要求 | 命中证据 | 待补关键词 |\n")
	b.WriteString("|---|---|---|---|---|\n")
	for i, item := range r.Items {
		evidence := "—"
		if item.Hit != nil {
			c := item.Hit.Chunk
			where := c.Path
			if c.Line > 0 {
				where += fmt.Sprintf(":%d", c.Line)
			}
			evidence = fmt.Sprintf("%s（%s，%.2f）", where, c.Section, item.Score)
		}
		missing := strings.Join(item.Missing, "、")
		if len(item.Absent) > 0 {
			if missing != "" {
				missing += "；"
			}
			missing += "语料无记录：" + strings.Join(item.Absent, "、")
		}
		fmt.Fprintf(&b, "| %d | %s | %s | %s | %s |\n",
			i+1, item.Verdict, mdCell(item.Requirement, 46), mdCell(evidence, 54), mdCell(missing, 32))
	}
	return b.String()
}

func mdCell(s string, width int) string {
	s = strings.ReplaceAll(s, "|", "/")
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > width {
		return string(r[:width]) + "…"
	}
	return s
}
