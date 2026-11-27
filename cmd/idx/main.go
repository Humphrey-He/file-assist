// Command idx 是面试文档库的索引与检索工具。
//
//	idx stats                       索引与复习进度概览
//	idx search "分布式事务" -n 10    全文检索，结果显示 文件:行号
//	idx card   -tag Agent           随机抽卡
//	idx review -n 10 -tag Go        按遗忘曲线复习
//
// 做成 CLI 而不是直接上界面：中文检索的成败取决于分词和切块，
// 这两件事在终端里就能验证，做界面之前得先确认搜得准。
package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"math/rand"
	"os"
	"strings"
	"time"
	"unicode"

	"interviewdeck/internal/imdex"
)

const (
	ansiReset  = "\x1b[0m"
	ansiDim    = "\x1b[2m"
	ansiBold   = "\x1b[1m"
	ansiCyan   = "\x1b[36m"
	ansiYellow = "\x1b[33m"
	ansiGreen  = "\x1b[32m"
	ansiRed    = "\x1b[31m"
	ansiMag    = "\x1b[35m"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd := os.Args[1]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	root := fs.String("root", "D:/面试用", "文档库根目录")
	n := fs.Int("n", 10, "返回/复习条数")
	tag := fs.String("tag", "", "只保留路径含该标签的结果")
	format := fs.String("fmt", "", "只保留指定格式：md / html / docx")
	fold := fs.Int("fold", 0, "每篇文档最多保留几条结果，0 表示不折叠")
	verbose := fs.Bool("v", false, "打印耗时")
	all := fs.Bool("all", false, "复习时忽略到期时间，随机抽")
	rebuild := fs.Bool("rebuild", false, "忽略缓存强制重建")
	jdFile := fs.String("file", "", "从文件读取 JD 文本")
	jdStdin := fs.Bool("stdin", false, "从标准输入读取 JD 文本")

	// Go 的 flag 包遇到第一个位置参数就停止解析，而这里习惯把关键词写前面、
	// 参数写后面（idx search "事务" -n 3），所以先把两者分开再各自处理。
	flagArgs, positional := splitArgs(os.Args[2:], map[string]bool{"v": true, "all": true, "rebuild": true, "stdin": true})
	_ = fs.Parse(flagArgs)

	chunks, grams, st, err := imdex.Open(*root, *rebuild)
	if err != nil {
		fmt.Fprintf(os.Stderr, "扫描失败: %v\n", err)
		os.Exit(1)
	}

	switch cmd {
	case "stats":
		printStats(st, *root)
	case "search":
		q := strings.Join(positional, " ")
		if q == "" {
			fmt.Fprintln(os.Stderr, "缺少查询词")
			os.Exit(2)
		}
		runSearch(chunks, grams, q, *n, *tag, *format, *fold, *verbose, st)
	case "card":
		runCard(chunks, *n, *tag)
	case "review":
		runReview(chunks, *n, *tag, *all)
	case "jd":
		text := strings.Join(positional, " ")
		if *jdFile != "" {
			raw, err := os.ReadFile(*jdFile)
			if err != nil {
				fmt.Fprintln(os.Stderr, "读取 JD 失败:", err)
				os.Exit(1)
			}
			text = string(raw)
		} else if *jdStdin {
			raw, err := io.ReadAll(os.Stdin)
			if err != nil {
				fmt.Fprintln(os.Stderr, "读取 JD 失败:", err)
				os.Exit(1)
			}
			text = string(raw)
		}
		if strings.TrimSpace(text) == "" {
			fmt.Fprintln(os.Stderr, "缺少 JD 文本：idx jd \"岗位描述\" / idx jd -file jd.txt / idx jd -stdin")
			os.Exit(2)
		}
		runJD(imdex.JDIndex(imdex.NewIndexWith(chunks, grams)), text, *n)
	default:
		usage()
		os.Exit(2)
	}
}

// splitArgs 把 -flag value 和位置参数分开，让参数可以写在关键词后面。
// --flag=value 形式不再吞下一个参数。
func splitArgs(args []string, isBool map[string]bool) (flags, positional []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if len(a) > 1 && a[0] == '-' {
			flags = append(flags, a)
			name := strings.TrimLeft(a, "-")
			if !isBool[name] && !strings.Contains(a, "=") && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		positional = append(positional, a)
	}
	return flags, positional
}

func usage() {
	fmt.Print(`面试文档库检索工具

  idx stats                       索引与复习进度概览
  idx search "关键词" -n 10        全文检索，中文按二元组匹配
  idx card -tag 目录名             随机抽一张复习卡
  idx review -n 10 -tag Go        按遗忘曲线复习（g 会 / h 模糊 / a 不会）
  idx search "Redis" -tag 中间件    按目录标签过滤
  idx search "事务" -fmt docx       按格式过滤：md / html / docx
  idx search "分布式事务" -fold 2    每篇文档最多 2 条
  idx search "\"精确短语\" -排除"     引号取精确短语，减号排除
  idx search "事务" -v -rebuild     看耗时 / 强制重建索引
  idx jd -file jd.txt               JD 匹配，输出硬命中/缺口矩阵
  idx jd "熟悉 Redis 持久化"         直接粘贴 JD 文本
  idx jd -stdin < jd.txt            从管道读 JD
`)
}

func printStats(st imdex.Stats, root string) {
	src := "磁盘缓存"
	if !st.Cached {
		src = "全量重建 " + st.Elapsed.Round(time.Millisecond).String()
	}
	fmt.Printf("%s索引概览%s  %s%s%s  %s(%s)%s\n",
		ansiBold, ansiReset, ansiDim, root, ansiReset, ansiYellow, src, ansiReset)
	if !st.Cached {
		fmt.Printf("  遇到文档文件   %s%d%s\n", ansiCyan, st.Files, ansiReset)
		fmt.Printf("  内容重复跳过   %s%d%s 篇\n", ansiYellow, st.Duplicates, ansiReset)
		fmt.Printf("  过大/读失败    %s%d%s 篇\n", ansiDim, st.Skipped, ansiReset)
	}
	fmt.Printf("  实际索引       %s%d%s 篇\n", ansiGreen, st.Indexed, ansiReset)
	fmt.Printf("  切出小节       %s%d%s 块\n", ansiCyan, st.Chunks, ansiReset)
	fmt.Printf("  正文字符       %s%d%s 字\n", ansiCyan, st.Chars, ansiReset)

	db, _ := imdex.LoadReviews()
	sum := db.Summarize(time.Now())
	fmt.Printf("\n%s复习进度%s  %s有记录 %d 张 · 今日到期 %s%d%s · %s强化池 %d 张%s · 已掌握 %d 张 · 累计忘记 %d 次%s\n\n",
		ansiBold, ansiReset, ansiDim, sum.Tracked, ansiYellow, sum.Due, ansiReset,
		ansiDim, sum.Weak, ansiReset, sum.Mastered, sum.Lapses, ansiReset)
	if sum.Due > 0 {
		fmt.Printf("  可以跑了：%sidx review%s\n", ansiGreen, ansiReset)
	}
}

func runSearch(chunks []imdex.Chunk, grams map[string][]int32, query string, limit int, tag, format string, fold int, verbose bool, st imdex.Stats) {
	begin := time.Now()
	ix := imdex.NewIndexWith(chunks, grams)
	if db, err := imdex.LoadReviews(); err == nil {
		ix.ApplyReview(db)
	}
	hits := ix.SearchFormat(query, 0, format)
	if tag != "" {
		kept := hits[:0]
		for _, h := range hits {
			if strings.Contains(strings.Join(h.Chunk.Tags, "/"), tag) {
				kept = append(kept, h)
			}
		}
		hits = kept
	}
	hits = imdex.FoldByDoc(hits, fold)
	total := len(hits)
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	elapsed := time.Since(begin)

	fmt.Printf("%s「%s」%s  %s%d 条命中%s / %d 块索引  %s检索 %s%s\n\n",
		ansiBold, query, ansiReset, ansiGreen, total, ansiReset, len(chunks),
		ansiDim, elapsed.Round(time.Microsecond), ansiReset)
	if verbose {
		fmt.Printf("%s  扫描 %.2fs · 缓存命中=%v%s\n\n", ansiDim, st.Elapsed.Seconds(), st.Cached, ansiReset)
	}

	if len(hits) == 0 {
		fmt.Println(ansiDim + "  没有命中。换个说法，或去掉 -tag 限制试试。" + ansiReset)
		return
	}

	for i, h := range hits {
		c := h.Chunk
		kind, kindColor := "正文", ansiDim
		if h.TitleMatch {
			kind, kindColor = "标题", ansiYellow
		}
		fmt.Printf("%s%2d.%s %s[%s]%s %s[%s]%s %s%s%s\n", ansiBold, i+1, ansiReset, ansiDim, c.Format, ansiReset, kindColor, kind, ansiReset, ansiCyan, c.Section, ansiReset)
		// 路径:行号 —— VS Code 里 Ctrl+P 粘贴可直达
		fmt.Printf("    %s%s:%s%d%s\n", ansiDim, c.Path, ansiMag, c.Line, ansiReset)
		if len(c.Tags) > 0 {
			fmt.Printf("    %s%s%s\n", ansiYellow, strings.Join(c.Tags, " › "), ansiReset)
		}
		fmt.Printf("    %s\n", snippet(c.Body, query, 190))
		fmt.Printf("    %sscore %.2f · %d 词元%s\n\n", ansiDim, h.Score, h.Terms, ansiReset)
	}
}

// runJD 把岗位要求逐条对照文档库，打印「硬命中 / 缺口」矩阵。
func runJD(ix *imdex.Index, jd string, limit int) {
	rep := imdex.AnalyzeJD(ix, jd)
	fmt.Printf("%sJD 匹配%s  %d 条要求 · 硬命中 %s%d%s · 弱命中 %s%d%s · 缺口 %s%d%s\n\n",
		ansiBold, ansiReset, len(rep.Items),
		ansiGreen, rep.Hard, ansiReset, ansiYellow, rep.Weak, ansiReset, ansiRed, rep.Gap, ansiReset)
	if len(rep.Items) == 0 {
		fmt.Println(ansiDim + "  没解析出要求项。每行写一条，或直接用 -file 传 JD 文件。" + ansiReset)
		return
	}

	shown := rep.Items
	if limit > 0 && len(shown) > limit {
		shown = shown[:limit]
		fmt.Printf("%s  只显示前 %d 条，完整结果用 -n 40%s\n\n", ansiDim, limit, ansiReset)
	}
	gapWords := []string{}
	for i, item := range shown {
		color := ansiYellow
		switch item.Verdict {
		case imdex.JDHard:
			color = ansiGreen
		case imdex.JDGap:
			color = ansiRed
		}
		fmt.Printf("%s%2d.%s %s%s%s %s\n", ansiBold, i+1, ansiReset, color, item.Verdict, ansiReset, truncate(item.Requirement, 80))
		if item.Hit != nil {
			c := item.Hit.Chunk
			where := c.Path
			if c.Line > 0 {
				where += fmt.Sprintf(":%d", c.Line)
			}
			fmt.Printf("    %s证据 %s · %s · score %.2f · 覆盖 %.0f%%%s\n",
				ansiDim, where, c.Section, item.Score, item.Coverage*100, ansiReset)
		}
		if len(item.Missing) > 0 {
			fmt.Printf("    %s待补 %s%s\n", ansiDim, strings.Join(item.Missing, "、"), ansiReset)
		}
		if len(item.Absent) > 0 {
			fmt.Printf("    %s语料无记录 %s%s\n", ansiDim, strings.Join(item.Absent, "、"), ansiReset)
			if item.Verdict == imdex.JDGap {
				gapWords = append(gapWords, item.Absent...)
			}
		}
		fmt.Println()
	}
	if len(gapWords) > 0 {
		fmt.Printf("%s缺口关键词%s  %s%s%s\n\n", ansiBold, ansiReset, ansiRed, strings.Join(uniq(gapWords), "、"), ansiReset)
	}
}

func uniq(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func runCard(chunks []imdex.Chunk, n int, tag string) {
	pool := filterTag(chunks, tag)
	if len(pool) == 0 {
		fmt.Println("该标签下没有卡片")
		return
	}
	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	perm := r.Perm(len(pool))
	if n > len(pool) {
		n = len(pool)
	}
	for i := 0; i < n; i++ {
		c := pool[perm[i]]
		fmt.Printf("%s──── 卡片 %d/%d ────%s\n", ansiBold, i+1, n, ansiReset)
		fmt.Printf("%s%s%s\n", ansiCyan, c.Section, ansiReset)
		fmt.Printf("%s%s:%d%s\n", ansiDim, c.Path, c.Line, ansiReset)
		fmt.Println(truncate(c.Body, 420))
		fmt.Println()
	}
}

// runReview 是复习主循环：先到期卡片，再补没复习过的新卡。
func runReview(chunks []imdex.Chunk, n int, tag string, ignoreDue bool) {
	db, _ := imdex.LoadReviews()
	now := time.Now()
	pool := filterTag(chunks, tag)

	var due, fresh []imdex.Chunk
	for _, c := range pool {
		st := db.States[c.Hash]
		switch {
		case st == nil:
			fresh = append(fresh, c)
		case ignoreDue || st.Due <= now.Unix():
			due = append(due, c)
		}
	}

	picks := due
	if len(picks) < n {
		// 新卡随机抽，避免每次都从头几篇开始
		r := rand.New(rand.NewSource(now.UnixNano()))
		perm := r.Perm(len(fresh))
		for i := 0; i < len(perm) && len(picks) < n; i++ {
			picks = append(picks, fresh[perm[i]])
		}
	}
	if len(picks) > n {
		picks = picks[:n]
	}

	sum := db.Summarize(now)
	fmt.Printf("%s复习%s  到期 %s%d%s 张 · 有记录 %d 张 · 新卡 %d 张 · 本次 %d 张\n\n",
		ansiBold, ansiReset, ansiYellow, len(due), ansiReset, sum.Tracked, len(fresh), len(picks))
	if len(picks) == 0 {
		fmt.Println(ansiDim + "今天没有到期的卡片。想随机抽用 -all。" + ansiReset)
		return
	}

	var got, hard, again, skipped int
	sc := bufio.NewScanner(os.Stdin)
	for i := range picks {
		c := picks[i]
		fmt.Printf("%s──── %d/%d ────%s %s%s%s\n", ansiBold, i+1, len(picks), ansiReset, ansiCyan, c.Section, ansiReset)
		fmt.Printf("%s%s:%d%s\n\n", ansiDim, c.Path, c.Line, ansiReset)
		fmt.Println(truncate(c.Body, 600))
		fmt.Printf("\n  %s会(g)%s / %s模糊(h)%s / %s不会(a)%s / 跳过(s) / 退出(q) > ",
			ansiGreen, ansiReset, ansiYellow, ansiReset, ansiRed, ansiReset)

		if !sc.Scan() {
			fmt.Println()
			break
		}
		line := strings.ToLower(strings.TrimSpace(sc.Text()))
		fmt.Println()
		switch line {
		case "q", "quit":
			i = len(picks) // 跳出循环
		case "s", "skip":
			skipped++
		case "a", "again":
			st := db.Mark(c.Hash, imdex.Again, now)
			again++
			fmt.Printf("  %s明天再来%s（等级归零，累计忘记 %d 次）\n\n", ansiRed, ansiReset, st.Lapses)
		case "h", "hard":
			db.Mark(c.Hash, imdex.Hard, now)
			hard++
			fmt.Printf("  %s间隔减半%s\n\n", ansiYellow, ansiReset)
		default: // 回车或 g 都算会
			st := db.Mark(c.Hash, imdex.Good, now)
			got++
			dd := time.Unix(st.Due, 0).Sub(now).Hours() / 24
			fmt.Printf("  %s等级 %d%s · 下次 %.0f 天后\n\n", ansiGreen, st.Level, ansiReset, dd)
		}
	}

	if err := db.Save(); err != nil {
		fmt.Fprintf(os.Stderr, "%s进度保存失败: %v%s\n", ansiRed, err, ansiReset)
	}
	fmt.Printf("%s本轮%s  会 %d · 模糊 %d · 不会 %d · 跳过 %d\n",
		ansiBold, ansiReset, got, hard, again, skipped)
	after := db.Summarize(time.Now())
	fmt.Printf("累计  已跟踪 %d 张 · 已掌握 %d 张 · 累计忘记 %d 次\n", after.Tracked, after.Mastered, after.Lapses)
}

func filterTag(chunks []imdex.Chunk, tag string) []imdex.Chunk {
	if tag == "" {
		return chunks
	}
	out := make([]imdex.Chunk, 0, len(chunks))
	for _, c := range chunks {
		if strings.Contains(strings.Join(c.Tags, "/"), tag) {
			out = append(out, c)
		}
	}
	return out
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// snippet 取命中词附近的上下文，并把命中的词元高亮出来。
func snippet(body, query string, width int) string {
	body = strings.ReplaceAll(body, "\n", " ")
	body = strings.Join(strings.Fields(body), " ")
	runes := []rune(body)
	terms := highlightTerms(query)

	start := 0
	lower := strings.ToLower(body)
	for _, t := range terms {
		if t == "" {
			continue
		}
		if idx := strings.Index(lower, t); idx >= 0 {
			start = len([]rune(body[:idx]))
			break
		}
	}
	start -= width / 3
	if start < 0 {
		start = 0
	}
	end := start + width
	if end > len(runes) {
		end = len(runes)
	}
	out := string(runes[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(runes) {
		out += "…"
	}
	return highlight(out, terms)
}

// highlightTerms 只取长度 ≥2 的词元，单字高亮满屏都是没有信息量。
func highlightTerms(query string) []string {
	var out []string
	for _, f := range strings.Fields(strings.ToLower(query)) {
		var b []rune
		for _, r := range f {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				b = append(b, r)
			}
		}
		if len(b) >= 2 {
			out = append(out, string(b))
		}
	}
	return out
}

func highlight(s string, terms []string) string {
	for _, t := range terms {
		if t == "" {
			continue
		}
		var b strings.Builder
		lower := strings.ToLower(s)
		for {
			i := strings.Index(lower, t)
			if i < 0 {
				b.WriteString(s)
				break
			}
			b.WriteString(s[:i])
			b.WriteString(ansiRed + s[i:i+len(t)] + ansiReset)
			s = s[i+len(t):]
			lower = lower[i+len(t):]
		}
		s = b.String()
	}
	return s
}
