// Command app 是 interview-deck 的图形界面。
//
// 三栏：左标签、中结果、右正文。刻意做得简单——复习时真正要的是
// 「输入关键词 → 看到命中 → 读全文」，不是好看的壳子。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/base/textview/highlight"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"interviewdeck/internal/imdex"
	"interviewdeck/internal/workplaces"
)

const (
	colBg       = 0xffffff
	colSide     = 0xf4f5f7
	colText     = 0x1f2328
	colMuted    = 0x6b7280
	colAccent   = 0x2563eb
	colPicked   = 0xeaf0fe
	colLine     = 0xe3e6ea
	maxResults  = 60
	sideWidth   = 200
	detailGrow  = 1.25
	centerGrow  = 1.0
	rowEstimate = 54
)

// deckState 是当前工作区加载好的索引；切换工作区时整体替换。
type deckState struct {
	ix     *imdex.Index
	chunks []imdex.Chunk
	roots  []string
	st     imdex.Stats
}

func loadDeckState(roots []string) *deckState {
	if len(roots) == 0 {
		return &deckState{ix: imdex.NewIndex(nil)}
	}
	chunks, grams, st, err := imdex.OpenRoots(roots, false)
	if err != nil {
		fmt.Fprintln(os.Stderr, "建立索引失败:", err)
		return &deckState{ix: imdex.NewIndex(nil), roots: roots, st: st}
	}
	return &deckState{ix: imdex.NewIndexWith(chunks, grams), chunks: chunks, roots: roots, st: st}
}

func main() {
	initial := ""
	var overrides []string
	args := os.Args[1:]
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-q":
			if i+1 < len(args) {
				initial = args[i+1]
				i++
			}
		default:
			// 命令行给的文件夹是一次性覆盖，不写回工作区配置。
			overrides = append(overrides, args[i])
		}
	}

	store, err := workplaces.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "读取工作区失败:", err)
		os.Exit(1)
	}
	roots := store.Current().Roots
	if len(overrides) > 0 {
		roots = overrides
	}
	state := loadDeckState(roots)
	fmt.Printf("已索引 %d 篇 / %d 块（缓存命中=%v）\n", state.st.Indexed, state.st.Chunks, state.st.Cached)

	nsgo.Run(func(cx *core.Scope) core.Node {
		return rootHost(cx, store, state, initial)
	}, nsgo.WindowSize(1240, 800))
}

// rootHost 在工作区栏之上维护当前索引。切换/新增工作区时在后台重建索引，
// 完成后用 cx.Post 回到 UI 线程整体替换下面的视图树。
func rootHost(cx *core.Scope, store *workplaces.Store, initialState *deckState, initial string) core.Node {
	state := core.NewSignal(cx, initialState)
	status := core.NewSignal(cx, "")

	reload := func(roots []string) {
		status.Set("正在重建索引…")
		go func() {
			next := loadDeckState(roots)
			cx.Post(func() {
				state.Set(next)
				status.Set("")
			})
		}()
	}

	return core.View{
		Style: core.Style{Width: core.Pct(100), Height: core.Pct(100), Direction: core.Column},
		Children: []core.Node{
			workplaceBar(cx, store, state, status, reload),
			core.View{
				Style: core.Style{FlexGrow: 1, FlexShrink: 1, Width: core.Pct(100)},
				Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
					st := state.Get()
					return rootView(cx, st, initial)
				})},
			},
		},
	}
}

// workplaceBar 是左上角的工作区栏：切换、新建、给当前工作区添加文件夹。
func workplaceBar(cx *core.Scope, store *workplaces.Store, state *core.Signal[*deckState], status *core.Signal[string], reload func([]string)) core.Node {
	newName := core.NewSignal(cx, "")
	newRoot := core.NewSignal(cx, "")
	active := core.NewSignal(cx, store.Active)

	actionButton := func(label string, fn func()) core.Node {
		return core.View{
			OnPress: func(core.PressEvent) { fn() },
			Style:   core.Style{Padding: core.Symmetric(4, 10), CornerRadius: 5, Background: core.RGB(colAccent)},
			Children: []core.Node{core.Text{
				Content: label,
				Style:   core.Style{FontSize: 11, Color: core.RGB(0xffffff)},
			}},
		}
	}

	return core.View{
		Style: core.Style{
			Width: core.Pct(100), Padding: core.All(8), Gap: 6,
			Background: core.RGB(colSide),
		},
		Children: []core.Node{
			core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter}, Children: []core.Node{
				core.Text{Content: "工作区", Style: core.Style{FontSize: 12, Color: core.RGB(colMuted)}},
				core.View{Style: core.Style{Width: core.Pt(180)}, Children: []core.Node{ui.Select[string]{
					OptionsFunc: func() []ui.Option[string] {
						out := make([]ui.Option[string], 0)
						for _, name := range store.Names() {
							out = append(out, ui.Option[string]{Value: name, Label: name})
						}
						return out
					},
					Value: active.Get,
					OnChange: func(name string) {
						if store.Switch(name) == nil {
							active.Set(name)
							reload(store.Current().Roots)
						}
					},
					Placeholder: "选择工作区",
					Style:       core.Style{Width: core.Pct(100), FontSize: 11},
				}}},
				core.Text{
					ContentFunc: func() string {
						w := store.Current()
						if w == nil {
							return ""
						}
						return fmt.Sprintf("%d 个文件夹 · %d 块", len(w.Roots), len(state.Get().chunks))
					},
					Style: core.Style{FontSize: 11, Color: core.RGB(colMuted)},
				},
				core.Text{ContentFunc: status.Get, Style: core.Style{FontSize: 11, Color: core.RGB(0xa35b00)}},
			}},
			core.View{Style: core.Style{Direction: core.Row, Gap: 6, AlignItems: core.AlignCenter}, Children: []core.Node{
				core.View{Style: core.Style{Width: core.Pt(160)}, Children: []core.Node{ui.Input{
					Value: newName.Get, OnChange: newName.Set, Placeholder: "新工作区名称",
				}}},
				actionButton("新建", func() {
					if store.Create(newName.Get(), nil) == nil {
						active.Set(store.Active)
						newName.Set("")
						reload(store.Current().Roots)
					}
				}),
				core.View{Style: core.Style{Width: core.Pt(280)}, Children: []core.Node{ui.Input{
					Value: newRoot.Get, OnChange: newRoot.Set, Placeholder: "添加文件夹路径（可多个，分号隔开）",
				}}},
				actionButton("添加", func() {
					name := store.Active
					for _, r := range strings.Split(newRoot.Get(), ";") {
						if strings.TrimSpace(r) == "" {
							continue
						}
						_ = store.AddRoot(name, r)
					}
					newRoot.Set("")
					reload(store.Current().Roots)
				}),
			}},
		},
	}
}

// hitBatch 包一层指针：core.Signal 要求 comparable，而 []imdex.Hit 不是；
// 每次替换整个批次指针，比逐项深比较更省。
type hitBatch struct{ items []imdex.Hit }

// jdBatch 同理：core.Signal 要求 comparable，JD 结果里也有切片。
type jdBatch struct{ items []imdex.JDItem }

func rootView(cx *core.Scope, s *deckState, initial string) core.Node {
	query := core.NewSignal(cx, initial)
	tag := core.NewSignal(cx, "")
	format := core.NewSignal(cx, "")
	fold := core.NewSignal(cx, true)
	outline := core.NewSignal(cx, "")
	hits := core.NewSignal(cx, &hitBatch{})
	sel := core.NewSignal(cx, 0)
	viewMode := core.NewSignal(cx, "section")
	centerMode := core.NewSignal(cx, "search")
	jdText := core.NewSignal(cx, "")
	jdItems := core.NewSignal(cx, &jdBatch{})
	docSearch := textview.NewSearch(cx)
	docSearch.Open()

	// run 是唯一的检索入口：关键词和格式走索引，标签在结果上按路径过滤。
	run := func(q, t, f string) {
		outline.Set("")
		if strings.TrimSpace(q) == "" {
			hits.Set(&hitBatch{})
			sel.Set(0)
			docSearch.SetQuery("")
			return
		}
		res := s.ix.SearchFormat(q, 0, f)
		if t != "" {
			kept := res[:0]
			for _, h := range res {
				if strings.Contains(strings.Join(h.Chunk.Tags, "/"), t) {
					kept = append(kept, h)
				}
			}
			res = kept
		}
		if fold.Get() {
			res = imdex.FoldByDoc(res, 2)
		}
		if len(res) > maxResults {
			res = res[:maxResults]
		}
		hits.Set(&hitBatch{items: res})
		// 默认选中第一条标题命中，让「优先看」的那一栏先落到右栏。
		first := 0
		for i, h := range res {
			if h.TitleMatch {
				first = i
				break
			}
		}
		sel.Set(first)
		word := ""
		if len(res) > 0 {
			word = pickHighlight(q, res[first].Chunk.Body)
		}
		docSearch.SetQuery(word)
	}

	// 带了 -q 就先把首屏结果填好，省得每次启动都要手打一遍
	if strings.TrimSpace(initial) != "" {
		run(initial, "", "")
	}

	// 复习提示条：点一下直接把一张到期卡片填进结果列表。
	db, _ := imdex.LoadReviews()
	now := time.Now()
	sum := db.Summarize(now)
	reviewHint := fmt.Sprintf("今日复习 %d 张 · 强化池 %d 张", sum.Due, sum.Weak)
	showReview := func() {
		var pick imdex.Chunk
		for _, c := range s.chunks {
			st := db.States[c.Hash]
			if st == nil || st.Due > now.Unix() {
				continue
			}
			if db.Weak[c.Hash] {
				pick = c
				break
			}
			if pick.Path == "" {
				pick = c
			}
		}
		if pick.Path == "" {
			return
		}
		outline.Set("")
		hits.Set(&hitBatch{items: []imdex.Hit{{Chunk: pick, Score: 1}}})
		sel.Set(0)
		docSearch.SetQuery("")
	}

	// JD 索引重建要 1.5 秒，检索模式用不到：首次点「开始匹配」才建，且只建一次。
	var jdOnce sync.Once
	var jdix *imdex.Index
	getJDIndex := func() *imdex.Index {
		jdOnce.Do(func() { jdix = imdex.JDIndex(s.ix) })
		return jdix
	}

	// JD 匹配用同一套打分器，但证据源排除岗位材料，避免拿 JD 匹配 JD。
	onJD := func(text string) {
		rep := imdex.AnalyzeJD(getJDIndex(), text)
		jdItems.Set(&jdBatch{items: rep.Items})
	}
	onJDPick := func(i int) {
		items := jdItems.Get().items
		if i < 0 || i >= len(items) || items[i].Hit == nil {
			return
		}
		outline.Set("")
		hits.Set(&hitBatch{items: []imdex.Hit{*items[i].Hit}})
		sel.Set(0)
		docSearch.SetQuery("")
	}

	return core.View{
		Style: core.Style{
			Width: core.Pct(100), Height: core.Pct(100),
			Direction: core.Row, Background: core.RGB(colBg),
		},
		Children: []core.Node{
			sidePanel(cx, s.chunks, tag, centerMode, func(t string) {
				tag.Set(t)
				run(query.Get(), t, format.Get())
			}),
			core.Dynamic(func(cx *core.Scope) core.Node {
				if centerMode.Get() == "jd" {
					return jdPanel(jdText, jdItems, onJD, onJDPick)
				}
				return centerPanel(cx, query, format, fold, hits, sel, outline, reviewHint, func(q string) {
					query.Set(q)
					run(q, tag.Get(), format.Get())
				}, func(f string) {
					format.Set(f)
					run(query.Get(), tag.Get(), f)
				}, func() {
					fold.Set(!fold.Get())
					run(query.Get(), tag.Get(), format.Get())
				}, showReview)
			}),
			detailPanel(cx, s.chunks, outline, viewMode, docSearch, hits, sel),
		},
	}
}

// pickHighlight 从检索式里挑一个正文里真的出现的片段做高亮。
//
// 检索按 bigram 覆盖率打分，命中块未必含完整检索词：「分布式事务」可能
// 正文只写了「事务」。先试整词，再试每个汉字的相邻二元组，保证高亮看得见。
func pickHighlight(q, body string) string {
	fields := strings.Fields(q)
	best := ""
	for _, f := range fields {
		if len([]rune(f)) > len([]rune(best)) {
			best = f
		}
	}
	for _, f := range fields {
		if strings.Contains(body, f) {
			return f
		}
	}
	rs := []rune(body)
	for _, f := range fields {
		fr := []rune(f)
		for i := len(fr) - 2; i >= 0; i-- {
			gram := string(fr[i : i+2])
			for j := 0; j+1 < len(rs); j++ {
				if string(rs[j:j+2]) == gram {
					return gram
				}
			}
		}
	}
	return best
}

// sidePanel 是左栏：一级目录当标签，点一下过滤结果。
func sidePanel(cx *core.Scope, chunks []imdex.Chunk, tag *core.Signal[string], centerMode *core.Signal[string], onPick func(string)) core.Node {
	tags := topTags(chunks, 15)

	items := []core.Node{
		core.Text{
			Content: "工作模式",
			Style:   core.Style{FontSize: 12, Color: core.RGB(colMuted), Padding: core.All(8)},
		},
		modeButton("检索", "search", centerMode),
		modeButton("JD 匹配", "jd", centerMode),
		core.View{
			Style: core.Style{Height: core.Pt(1), Background: core.RGB(colLine), Margin: core.All(4)},
		},
		core.Text{
			Content: "标签",
			Style:   core.Style{FontSize: 12, Color: core.RGB(colMuted), Padding: core.All(8)},
		},
		core.View{
			OnPress: func(core.PressEvent) { onPick("") },
			StyleFunc: func() core.Style {
				bg := core.RGB(0xffffff)
				if tag.Get() == "" {
					bg = core.RGB(colPicked)
				}
				return core.Style{Padding: core.All(8), CornerRadius: 6, Background: bg}
			},
			Children: []core.Node{core.Text{
				Content: "全部",
				StyleFunc: func() core.Style {
					c := core.RGB(colText)
					if tag.Get() == "" {
						c = core.RGB(colAccent)
					}
					return core.Style{FontSize: 13, Color: c}
				},
			}},
		},
	}

	for _, t := range tags {
		name := t
		items = append(items, core.View{
			OnPress: func(core.PressEvent) { onPick(name) },
			StyleFunc: func() core.Style {
				bg := core.RGB(0xffffff)
				if tag.Get() == name {
					bg = core.RGB(colPicked)
				}
				return core.Style{Padding: core.All(8), CornerRadius: 6, Background: bg}
			},
			Children: []core.Node{core.Text{
				ContentFunc: func() string { return name }, MaxLines: 1,
				StyleFunc: func() core.Style {
					c := core.RGB(colText)
					if tag.Get() == name {
						c = core.RGB(colAccent)
					}
					return core.Style{FontSize: 13, Color: c}
				},
			}},
		})
	}

	return core.View{
		Style: core.Style{
			Width: core.Pt(sideWidth), Height: core.Pct(100),
			Background: core.RGB(colSide), Padding: core.All(10), Gap: 2,
		},
		Children: items,
	}
}

// modeButton 是左栏的工作模式切换：检索 / JD 匹配。
func modeButton(label, key string, mode *core.Signal[string]) core.Node {
	return core.View{
		OnPress: func(core.PressEvent) { mode.Set(key) },
		StyleFunc: func() core.Style {
			bg := core.RGB(0xffffff)
			if mode.Get() == key {
				bg = core.RGB(colPicked)
			}
			return core.Style{Padding: core.All(8), CornerRadius: 6, Background: bg}
		},
		Children: []core.Node{core.Text{
			Content: label,
			StyleFunc: func() core.Style {
				c := core.RGB(colText)
				if mode.Get() == key {
					c = core.RGB(colAccent)
				}
				return core.Style{FontSize: 13, Color: c}
			},
		}},
	}
}

// jdPanel 是中栏的 JD 匹配模式：粘贴 JD → 逐条命中矩阵 → 点条目看证据。
func jdPanel(jdText *core.Signal[string], jdItems *core.Signal[*jdBatch], onJD func(string), onPick func(int)) core.Node {
	summary := func() string {
		items := jdItems.Get().items
		if len(items) == 0 {
			return "粘贴 JD 后点「开始匹配」"
		}
		hard, gap := 0, 0
		for _, it := range items {
			switch it.Verdict {
			case imdex.JDHard:
				hard++
			case imdex.JDGap:
				gap++
			}
		}
		return fmt.Sprintf("%d 条要求 · 硬命中 %d · 缺口 %d", len(items), hard, gap)
	}

	return core.View{
		Style: core.Style{
			FlexGrow: centerGrow, FlexShrink: 1, Height: core.Pct(100),
			Padding: core.All(14), Gap: 8, Background: core.RGB(colBg),
		},
		Children: []core.Node{
			core.Text{
				Content: "JD 匹配",
				Style:   core.Style{FontSize: 15, Color: core.RGB(colText)},
			},
			ui.Input{
				Value:       jdText.Get,
				OnChange:    jdText.Set,
				Multiline:   true,
				Placeholder: "粘贴岗位描述，每行一条要求…",
				Style:       core.Style{Height: core.Pt(110)},
			},
			core.View{
				OnPress: func(core.PressEvent) { onJD(jdText.Get()) },
				Style:   core.Style{Padding: core.Symmetric(6, 12), CornerRadius: 5, Background: core.RGB(colAccent)},
				Children: []core.Node{core.Text{
					Content: "开始匹配",
					Style:   core.Style{FontSize: 12, Color: core.RGB(0xffffff)},
				}},
			},
			core.Text{
				ContentFunc: summary,
				Style:       core.Style{FontSize: 12, Color: core.RGB(colMuted)},
			},
			core.View{
				Style: core.Style{FlexGrow: 1, Width: core.Pct(100)},
				Children: []core.Node{core.List{
					Count:         func() int { return len(jdItems.Get().items) },
					EstimatedSize: rowEstimate,
					Gap:           2,
					Key:           func(i int) any { return i },
					Empty: core.Text{
						Content: "粘贴 JD 后点「开始匹配」，结果按硬命中 / 弱命中 / 缺口逐条列出",
						Style:   core.Style{FontSize: 12, Color: core.RGB(colMuted), Padding: core.All(16)},
					},
					Row: func(cx *core.Scope, row core.ListRow) core.Node {
						return jdRow(jdItems, onPick, row.Index())
					},
				}},
			},
		},
	}
}

// jdRow 是命中矩阵里的一条：判定色标 + 要求 + 证据位置。
func jdRow(items *core.Signal[*jdBatch], onPick func(int), i int) core.Node {
	text := func() string {
		all := items.Get().items
		if i < 0 || i >= len(all) {
			return ""
		}
		return truncate(all[i].Requirement, 46)
	}
	where := func() string {
		all := items.Get().items
		if i < 0 || i >= len(all) {
			return ""
		}
		item := all[i]
		if item.Hit != nil {
			c := item.Hit.Chunk
			if c.Line > 0 {
				return fmt.Sprintf("%s:%d", c.Path, c.Line)
			}
			return c.Path
		}
		if len(item.Absent) > 0 {
			return "语料无记录：" + strings.Join(item.Absent, "、")
		}
		return "没有命中证据"
	}
	verdict := func() string {
		all := items.Get().items
		if i < 0 || i >= len(all) {
			return ""
		}
		return string(all[i].Verdict)
	}
	badgeColor := func() core.Color {
		all := items.Get().items
		if i < 0 || i >= len(all) {
			return core.RGB(colMuted)
		}
		switch all[i].Verdict {
		case imdex.JDHard:
			return core.RGB(0x16794a)
		case imdex.JDGap:
			return core.RGB(0xc0392b)
		default:
			return core.RGB(0xa35b00)
		}
	}

	return core.View{
		OnPress: func(core.PressEvent) { onPick(i) },
		StyleFunc: func() core.Style {
			return core.Style{Padding: core.All(8), CornerRadius: 6, Gap: 3, Background: core.RGB(0xffffff)}
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Row, Gap: 6},
				Children: []core.Node{
					core.Text{ContentFunc: verdict, StyleFunc: func() core.Style {
						return core.Style{FontSize: 11, Color: badgeColor()}
					}},
					core.Text{ContentFunc: text, MaxLines: 2, Style: core.Style{FontSize: 13, Color: core.RGB(colText), LineHeight: 18}},
				},
			},
			core.Text{ContentFunc: where, MaxLines: 1, Style: core.Style{FontSize: 11, Color: core.RGB(colMuted)}},
		},
	}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// centerPanel 是中栏：搜索框、结果数、上下两栏结果列表。
//
// 上栏是标题命中（文档标题 / 小节标题），优先看；下栏是只在正文里命中的
// 结果，用于次要浏览。两栏共用 sel，点任意一条都会送进右栏阅读。分组在
// 截断之后做，两栏各自的「前 N 条」就是各自栏里的前 N 条。
func centerPanel(cx *core.Scope, query, format *core.Signal[string], fold *core.Signal[bool], hits *core.Signal[*hitBatch], sel *core.Signal[int], outline *core.Signal[string], reviewHint string, onQuery func(string), onFormat func(string), onFold func(), onReview func()) core.Node {
	// indices 返回某一组在 hits.items 里的原始下标，保证两栏共用同一个 sel。
	indices := func(title bool) []int {
		hs := hits.Get().items
		out := make([]int, 0, len(hs))
		for i, h := range hs {
			if h.TitleMatch == title {
				out = append(out, i)
			}
		}
		return out
	}

	// 列表自己带滚动视口，但必须给它确定的高度：直接放进 flex 容器时会被
	// 内容撑开，滚不动。这里让 Scroll 本身当 flex child（FlexGrow 分到确定
	// 高度），列表用 ListViewportParent 跟着这个视口滚动。
	resultList := func(title bool, grow float32, bg uint32, empty string) core.Node {
		return core.Scroll{
			Style: core.Style{
				FlexGrow: grow, FlexShrink: 1, FlexBasis: core.Pt(0), Width: core.Pct(100),
				CornerRadius: 6, Background: core.RGB(bg),
			},
			Children: []core.Node{core.List{
				Viewport:      core.ListViewportParent,
				Count:         func() int { return len(indices(title)) },
				EstimatedSize: rowEstimate,
				Gap:           2,
				Key: func(i int) any {
					is := indices(title)
					if i < 0 || i >= len(is) {
						return i
					}
					return rowKey(hits.Get().items, is[i])
				},
				Empty: core.Text{
					Content: empty,
					Style:   core.Style{FontSize: 12, Color: core.RGB(colMuted), Padding: core.All(14)},
				},
				Row: func(cx *core.Scope, row core.ListRow) core.Node {
					is := indices(title)
					i := row.Index()
					if i < 0 || i >= len(is) {
						return core.Text{Content: ""}
					}
					return hitRow(hits, sel, outline, is[i])
				},
			}},
		}
	}

	bodyEmpty := func() string {
		if strings.TrimSpace(query.Get()) == "" {
			return "输入关键词开始检索"
		}
		if format.Get() == "doc" {
			return "旧版 .doc 暂不支持解析，请先转成 .docx"
		}
		return "没有正文命中，换个说法或格式试试"
	}

	return core.View{
		Style: core.Style{
			FlexGrow: centerGrow, FlexShrink: 1, Height: core.Pct(100),
			Padding: core.All(14), Gap: 8,
			Background: core.RGB(colBg),
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Width: core.Pct(100)},
				Children: []core.Node{ui.Input{
					Value:       query.Get,
					OnChange:    onQuery,
					Placeholder: "搜索：分布式事务 / GMP / Redis 持久化 …",
				}},
			},
			formatSwitch(format, fold, onFormat, onFold),
			core.Text{
				ContentFunc: func() string {
					t, b := len(indices(true)), len(indices(false))
					if t+b == 0 {
						return " "
					}
					return fmt.Sprintf("标题 %d · 正文 %d", t, b)
				},
				Style: core.Style{FontSize: 12, Color: core.RGB(colMuted)},
			},
			core.View{
				OnPress: func(core.PressEvent) { onReview() },
				Style:   core.Style{Padding: core.Symmetric(4, 8), CornerRadius: 5, Background: core.RGB(0xfff7e6)},
				Children: []core.Node{core.Text{
					Content: reviewHint,
					Style:   core.Style{FontSize: 11, Color: core.RGB(0xa35b00)},
				}},
			},
			core.Text{
				ContentFunc: func() string {
					return fmt.Sprintf("标题匹配 · %d 条（优先看）", len(indices(true)))
				},
				Style: core.Style{FontSize: 12, Color: core.RGB(colAccent), Padding: core.Symmetric(2, 4)},
			},
			resultList(true, 3, 0xf8faff, "没有标题匹配，看下面正文命中"),
			core.Text{
				ContentFunc: func() string {
					return fmt.Sprintf("正文匹配 · %d 条（次要）", len(indices(false)))
				},
				Style: core.Style{FontSize: 12, Color: core.RGB(colMuted), Padding: core.Symmetric(2, 4)},
			},
			resultList(false, 2, 0xffffff, bodyEmpty()),
		},
	}
}

// formatSwitch 是中间搜索栏下面的格式筛选：全部 / md / html / docx / doc。
func formatSwitch(format *core.Signal[string], fold *core.Signal[bool], onPick func(string), onFold func()) core.Node {
	items := []core.Node{}
	for _, f := range []struct{ key, label string }{
		{"", "全部"}, {"md", "md"}, {"html", "html"}, {"docx", "docx"}, {"doc", "doc"},
	} {
		key, label := f.key, f.label
		items = append(items, core.View{
			OnPress: func(core.PressEvent) { onPick(key) },
			StyleFunc: func() core.Style {
				bg := core.RGB(0xf4f5f7)
				if format.Get() == key {
					bg = core.RGB(colPicked)
				}
				return core.Style{Padding: core.Symmetric(4, 9), CornerRadius: 5, Background: bg}
			},
			Children: []core.Node{core.Text{
				Content: label,
				StyleFunc: func() core.Style {
					fg := core.RGB(colMuted)
					if format.Get() == key {
						fg = core.RGB(colAccent)
					}
					return core.Style{FontSize: 11, Color: fg}
				},
			}},
		})
	}
	items = append(items, core.View{
		OnPress: func(core.PressEvent) { onFold() },
		StyleFunc: func() core.Style {
			bg := core.RGB(0xf4f5f7)
			if fold.Get() {
				bg = core.RGB(colPicked)
			}
			return core.Style{Padding: core.Symmetric(4, 9), CornerRadius: 5, Background: bg}
		},
		Children: []core.Node{core.Text{
			ContentFunc: func() string {
				if fold.Get() {
					return "折叠 2/篇"
				}
				return "展开全部"
			},
			Style: core.Style{FontSize: 11, Color: core.RGB(colMuted)},
		}},
	})
	return core.View{Style: core.Style{Direction: core.Row, Gap: 4}, Children: items}
}

func rowKey(hs []imdex.Hit, i int) any {
	if i < 0 || i >= len(hs) {
		return i
	}
	return hs[i].Chunk.Hash
}

// hitRow 是结果列表的一行：小节标题 + 路径:行号。
func hitRow(hits *core.Signal[*hitBatch], sel *core.Signal[int], outline *core.Signal[string], i int) core.Node {
	pick := func() {
		hs := hits.Get().items
		if i >= 0 && i < len(hs) {
			outline.Set("")
			sel.Set(i)
		}
	}
	label := func() string {
		hs := hits.Get().items
		if i >= 0 && i < len(hs) {
			return fmt.Sprintf("[%s] %s", hs[i].Chunk.Format, hs[i].Chunk.Section)
		}
		return ""
	}
	where := func() string {
		hs := hits.Get().items
		if i >= 0 && i < len(hs) {
			c := hs[i].Chunk
			if c.Line > 0 {
				return fmt.Sprintf("%s:%d", c.Path, c.Line)
			}
			return c.Path
		}
		return ""
	}

	return core.View{
		OnPress: func(core.PressEvent) { pick() },
		StyleFunc: func() core.Style {
			bg := core.RGB(0xffffff)
			if sel.Get() == i {
				bg = core.RGB(colPicked)
			}
			return core.Style{Padding: core.All(8), CornerRadius: 6, Background: bg, Gap: 3}
		},
		Children: []core.Node{
			core.Text{
				ContentFunc: label, MaxLines: 2,
				Style: core.Style{FontSize: 13, Color: core.RGB(colText), LineHeight: 18},
			},
			core.Text{
				ContentFunc: where, MaxLines: 1,
				Style: core.Style{FontSize: 11, Color: core.RGB(colMuted)},
			},
		},
	}
}

// detailPanel 是右栏：选中结果的小节 / 全文 / HTML 视图。
//
// 小节视图直接渲染切块留下的 markdown 正文；全文视图读源文件重新渲染；
// HTML 视图读同目录同名 .html（库里的 html 是 md 转出来的期刊版）。
// 三者都交给 textview.TextView，命中词由 docSearch 高亮。
func detailPanel(cx *core.Scope, chunks []imdex.Chunk, outline *core.Signal[string], mode *core.Signal[string], search *textview.Search, hits *core.Signal[*hitBatch], sel *core.Signal[int]) core.Node {
	current := func() (imdex.Chunk, bool) {
		hs := hits.Get().items
		i := sel.Get()
		if i < 0 || i >= len(hs) {
			return imdex.Chunk{}, false
		}
		return hs[i].Chunk, true
	}

	// active 是大纲选中的块；没选大纲时就是当前搜索结果。
	active := func() (imdex.Chunk, bool) {
		c, ok := current()
		if !ok {
			return c, false
		}
		if s := outline.Get(); s != "" {
			for _, other := range chunks {
				if other.Path == c.Path && other.Section == s {
					return other, true
				}
			}
		}
		return c, true
	}

	sourcePath := func(c imdex.Chunk) string {
		return filepath.Join(c.Root, filepath.FromSlash(c.Path))
	}
	htmlPath := func(p string) string {
		if isHTMLPath(p) {
			return p // 结果本身就是 HTML 文档
		}
		return strings.TrimSuffix(p, filepath.Ext(p)) + ".html"
	}

	document := func(cx *core.Scope) core.Node {
		c, ok := active()
		if !ok {
			return core.Text{
				Content: "← 在中间搜索并点一条结果",
				Style:   core.Style{FontSize: 13, Color: core.RGB(colMuted), Width: core.Pct(100)},
			}
		}

		common := textview.TextView{
			Search:      search,
			Selectable:  true,
			Highlighter: highlight.New(cx),
			Styles: textview.Styles{
				textview.PartSearch:         {Background: core.RGB(0xfff1a8)},
				textview.PartSearchSelected: {Background: core.RGB(0xffc266)},
			},
		}

		switch mode.Get() {
		case "full":
			p := sourcePath(c)
			common.MarkdownFunc = func() string {
				text, err := imdex.ReadAsMarkdown(p)
				if err != nil {
					return fmt.Sprintf("读取失败：%s", err)
				}
				return text
			}
		case "html":
			p := htmlPath(sourcePath(c))
			if _, err := os.Stat(p); err != nil {
				return core.Text{
					Content: fmt.Sprintf("这篇是 %s 文档，没有同名 HTML 版本：%s（HTML 文档可直接搜到，选 .html 结果再点这里即可）", c.Format, p),
					Style:   core.Style{FontSize: 13, Color: core.RGB(colMuted), Width: core.Pct(100)},
				}
			}
			common.HTMLFunc = func() string {
				raw, err := os.ReadFile(p)
				if err != nil {
					return fmt.Sprintf("读取失败：%s", err)
				}
				return string(raw)
			}
		default:
			common.Markdown = c.Body
		}

		sc := core.Scroll{
			Style:    core.Style{FlexGrow: 1, Width: core.Pct(100)},
			Children: []core.Node{ui.TextView(common)},
		}
		// 全文模式把视图滚到命中行。行高是估算值，但足够把命中段带进视野；
		// 大纲切块没有源文件行号，就从头显示。
		if mode.Get() == "full" && c.Line > 0 {
			sc.ContentOffset = core.Point{Y: core.Points(float32((c.Line - 1) * 22))}
		}
		return sc
	}

	return core.View{
		Style: core.Style{
			Width: core.Pct(37), Height: core.Pct(100),
			Padding: core.All(18), Gap: 6,
			Background: core.RGB(colSide),
		},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string {
					if c, ok := active(); ok {
						return c.Section
					}
					return "未选中"
				},
				MaxLines: 3,
				Style:    core.Style{FontSize: 16, Color: core.RGB(colText), LineHeight: 24, Width: core.Pct(100)},
			},
			core.Text{
				ContentFunc: func() string {
					if c, ok := active(); ok {
						if c.Line > 0 {
							return fmt.Sprintf("%s:%d", c.Path, c.Line)
						}
						return c.Path
					}
					return ""
				},
				MaxLines: 1,
				Style:    core.Style{FontSize: 11, Color: core.RGB(colAccent), Width: core.Pct(100)},
			},
			core.Text{
				ContentFunc: func() string {
					if c, ok := active(); ok {
						if len(c.Tags) > 0 {
							return strings.Join(c.Tags, " › ")
						}
					}
					return ""
				},
				MaxLines: 1,
				Style:    core.Style{FontSize: 11, Color: core.RGB(colMuted), Width: core.Pct(100)},
			},
			modeSwitch(mode),
			core.View{
				Style: core.Style{Width: core.Pct(100)},
				Children: []core.Node{ui.Select[string]{
					OptionsFunc: func() []ui.Option[string] {
						c, ok := current()
						if !ok {
							return nil
						}
						seen := map[string]bool{}
						out := []ui.Option[string]{{Value: "", Label: "文档大纲"}}
						for _, other := range chunks {
							if other.Path != c.Path || other.Section == "" || seen[other.Section] {
								continue
							}
							seen[other.Section] = true
							out = append(out, ui.Option[string]{Value: other.Section, Label: other.Section})
						}
						return out
					},
					Value:       outline.Get,
					OnChange:    func(v string) { outline.Set(v) },
					Placeholder: "文档大纲",
					Style:       core.Style{Width: core.Pct(100), FontSize: 11},
				}},
			},
			core.View{
				Style: core.Style{Height: core.Pt(1), Background: core.RGB(colLine)},
			},
			core.Dynamic(document),
		},
	}
}

// isHTMLPath 判断文档是否是 html 格式。
func isHTMLPath(p string) bool {
	ext := strings.ToLower(filepath.Ext(p))
	return ext == ".html" || ext == ".htm"
}

// modeSwitch 是右栏视图切换：小节 / 全文 / HTML。
func modeSwitch(mode *core.Signal[string]) core.Node {
	items := []core.Node{}
	for _, m := range []struct{ key, label string }{
		{"section", "小节"}, {"full", "全文"}, {"html", "HTML"},
	} {
		name, label := m.key, m.label
		items = append(items, core.View{
			OnPress: func(core.PressEvent) { mode.Set(name) },
			StyleFunc: func() core.Style {
				bg := core.RGB(0xffffff)
				if mode.Get() == name {
					bg = core.RGB(colPicked)
				}
				return core.Style{Padding: core.Symmetric(4, 10), CornerRadius: 5, Background: bg}
			},
			Children: []core.Node{core.Text{
				Content: label,
				StyleFunc: func() core.Style {
					fg := core.RGB(colMuted)
					if mode.Get() == name {
						fg = core.RGB(colAccent)
					}
					return core.Style{FontSize: 11, Color: fg}
				},
			}},
		})
	}
	return core.View{Style: core.Style{Direction: core.Row, Gap: 4}, Children: items}
}

// topTags 统计一级目录出现次数，取前 n 个。
func topTags(chunks []imdex.Chunk, n int) []string {
	count := map[string]int{}
	for _, c := range chunks {
		if len(c.Tags) > 0 {
			count[c.Tags[0]]++
		}
	}
	type kv struct {
		k string
		v int
	}
	list := make([]kv, 0, len(count))
	for k, v := range count {
		list = append(list, kv{k, v})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].v != list[j].v {
			return list[i].v > list[j].v
		}
		return list[i].k < list[j].k
	})
	out := make([]string, 0, n)
	for i := 0; i < len(list) && i < n; i++ {
		out = append(out, list[i].k)
	}
	return out
}
