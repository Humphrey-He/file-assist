// Command app 是 interview-deck 的图形界面。
//
// 顶栏以搜索框为主角，工作区配置收进折叠面板；下面是左标签、中结果、
// 右正文三栏。键盘流：Ctrl+K 聚焦搜索、↑↓ 选结果、Enter 读全文、Esc 清空。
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
	maxResults = 60
	sideWidth  = 200
	centerGrow = 1.0
	// rowHeight 固定结果卡片高度，滑动指示条才能按 行号 × 行高 定位。
	rowHeight   = 58
	rowEstimate = rowHeight
)

var (
	uiTiming   = core.TimingConfig{Duration: 180 * time.Millisecond, Easing: core.BezierEasing(core.EaseOut)}
	chipSpring = core.SpringConfig{Stiffness: 260, Damping: 24}
	rowSpring  = core.SpringConfig{Stiffness: 320, Damping: 28}
)

// uiColors 是一组语义色，全部来自 NSGo 的主题 Palette。Palette 是 tracked
// 的：在 StyleFunc 里读它，系统切深浅色时会自动重绘，不再写死颜色。
type uiColors struct {
	bg, surface, side  core.Color
	text, muted        core.Color
	accent, accentText core.Color
	picked, line       core.Color
	warnBg, warnText   core.Color
	hard, weak, gap    core.Color
	searchHit          core.Color
}

func colors(cx *core.Scope) uiColors {
	p := cx.Palette()
	return uiColors{
		bg:         p.Background,
		surface:    p.Surface,
		side:       ui.Alpha(p.Text, 0.035),
		text:       p.Text,
		muted:      p.TextMuted,
		accent:     p.Accent,
		accentText: p.AccentText,
		picked:     ui.Alpha(p.Accent, 0.14),
		line:       p.Border,
		warnBg:     ui.Alpha(p.Warning, 0.14),
		warnText:   p.Warning,
		hard:       p.Success,
		weak:       p.Warning,
		gap:        p.Danger,
		searchHit:  ui.Alpha(p.Warning, 0.42),
	}
}

// uiTokens 把字号、间距、圆角和交互态收敛到一处。颜色仍从 Palette 派生，
// 因此系统切深浅色时无需改代码；尺寸是刻好的刻度，不再散落在各处。
type uiTokens struct {
	fsCaption, fsMeta, fsBody, fsTitle, fsHero core.Points
	sp1, sp2, sp3, sp4                         core.Points
	rSm, rMd, rLg                              core.Points
	hair                                       core.Points
	hover, hoverStrong, press                  core.Color
	chip                                       map[string]core.Color
}

func tokens(cx *core.Scope) uiTokens {
	p := cx.Palette()
	return uiTokens{
		fsCaption: 11, fsMeta: 12, fsBody: 13, fsTitle: 14, fsHero: 16,
		sp1: 2, sp2: 4, sp3: 8, sp4: 14,
		rSm: 5, rMd: 6, rLg: 10,
		hair:        1,
		hover:       ui.Alpha(p.Text, 0.055),
		hoverStrong: ui.Alpha(p.Accent, 0.22),
		press:       ui.Alpha(p.Text, 0.11),
		chip: map[string]core.Color{
			"md": p.Success, "html": p.Accent, "docx": p.Warning, "doc": p.TextMuted,
		},
	}
}

// interactive 给可点击视图补 hover 与按下反馈；selected 决定 hover 时保留哪种底色。
func interactive(s core.Style, t uiTokens, selected bool) core.Style {
	bg := t.hover
	if selected {
		bg = t.hoverStrong
	}
	s.Hover = &core.Style{Background: bg}
	s.Active = &core.Style{Transform: core.Transform{Scale: 0.97}, Background: t.press}
	return s
}

// motionAllowed 读取系统「减少动效」设置。所有动画入口都先过这道闸，
// 关了动效时直接把值落到终点，界面行为不变。
func motionAllowed(cx *core.Scope) bool {
	return !core.Untracked(cx, func() bool { return cx.Env().ReduceMotion() })
}

// animateTiming 用原生动画图把值推到终点；减少动效时直接落值。
func animateTiming(cx *core.Scope, v *core.AnimatedValue, to float64, cfg core.TimingConfig) {
	if !motionAllowed(cx) {
		v.Set(to)
		return
	}
	cx.StartAnimation(core.Timing(v, to, cfg), nil)
}

// animateSpring 与 animateTiming 同理，用于位置跟随。
func animateSpring(cx *core.Scope, v *core.AnimatedValue, to float64, cfg core.SpringConfig) {
	if !motionAllowed(cx) {
		v.Set(to)
		return
	}
	cx.StartAnimation(core.Spring(v, to, cfg), nil)
}

// emptyIcon 是空状态用的线条图形：圆角方框加一条内嵌横线。
func emptyIcon(t uiTokens, color core.Color) core.Node {
	return core.View{
		Style: core.Style{Direction: core.Column, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter,
			Padding: core.All(t.sp1), Gap: 5},
		Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pt(26), Height: core.Pt(26), CornerRadius: t.rMd,
				BorderWidth: 1.5, BorderColor: color}},
			core.View{Style: core.Style{Width: core.Pt(14), Height: core.Pt(2), CornerRadius: t.rSm, Background: color}},
		},
	}
}

// emptyState 区分「未输入 / 无结果 / 格式不支持」三种空状态。
func emptyState(cx *core.Scope, kind, msg string) core.Node {
	t, c := tokens(cx), colors(cx)
	icon := c.muted
	if kind == "idle" {
		icon = c.accent
	}
	if kind == "doc" {
		icon = c.warnText
	}
	return core.View{
		Style: core.Style{Width: core.Pct(100), Direction: core.Column, AlignItems: core.AlignCenter,
			JustifyContent: core.JustifyCenter, Padding: core.All(t.sp4), Gap: 10},
		Children: []core.Node{
			emptyIcon(t, icon),
			core.Text{Content: msg, Style: core.Style{
				FontSize: t.fsMeta, Color: c.muted, TextAlign: core.TextAlignCenter,
			}},
		},
	}
}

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
	ix := imdex.NewIndexWith(chunks, grams)
	if db, err := imdex.LoadReviews(); err == nil {
		ix.ApplyReview(db)
	}
	return &deckState{ix: ix, chunks: chunks, roots: roots, st: st}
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

// rootHost 维护当前索引与底部快捷键提示。切换/新增工作区时在后台重建索引，
// 完成后用 cx.Post 回到 UI 线程整体替换主视图。
func rootHost(cx *core.Scope, store *workplaces.Store, initialState *deckState, initial string) core.Node {
	state := core.NewSignal(cx, initialState)
	status := core.NewSignal(cx, "")
	managerMessage := core.NewSignal(cx, "")
	managePanel := core.NewSignal(cx, false)

	// 文件监听跟着当前工作区走：切换工作区时关掉旧的，给新的建一个。
	var (
		watchMu sync.Mutex
		watcher *imdex.Watcher
	)
	startWatch := func(roots []string, s *deckState) {
		watchMu.Lock()
		defer watchMu.Unlock()
		if watcher != nil {
			_ = watcher.Close()
			watcher = nil
		}
		if len(roots) == 0 || len(s.chunks) == 0 {
			return
		}
		w, err := imdex.NewWatcherWith(roots, s.chunks, s.ix.Grams(), s.st, func(ix *imdex.Index) {
			cx.Post(func() {
				cur := state.Get()
				next := &deckState{ix: ix, chunks: ix.Chunks(), roots: cur.roots, st: cur.st}
				next.st.Chunks = ix.Len()
				next.st.Cached = true
				state.Set(next)
				status.Set("文档已变化，索引已自动更新")
				time.AfterFunc(2*time.Second, func() {
					cx.Post(func() { status.Set("") })
				})
			})
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, "文件监听启动失败:", err)
			return
		}
		watcher = w
	}
	go startWatch(initialState.roots, initialState)

	reload := func(roots []string) {
		status.Set("正在重建索引…")
		go func() {
			next := loadDeckState(roots)
			cx.Post(func() {
				state.Set(next)
				status.Set("")
				go startWatch(roots, next)
			})
		}()
	}

	return core.View{
		Style: core.Style{Width: core.Pct(100), Height: core.Pct(100), Direction: core.Column},
		Children: []core.Node{
			core.View{
				Style: core.Style{FlexGrow: 1, FlexShrink: 1, Width: core.Pct(100)},
				Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
					st := state.Get()
					return rootView(cx, store, state, status, managerMessage, managePanel, reload, st, initial)
				})},
			},
			shortcutFooter(cx),
		},
	}
}

// shortcutFooter 是常驻的键盘流提示，放在窗口底部，按主题取色。
func shortcutFooter(cx *core.Scope) core.Node {
	t := tokens(cx)
	return core.View{
		StyleFunc: func() core.Style {
			c := colors(cx)
			return core.Style{Width: core.Pct(100), Padding: core.Symmetric(t.sp2, t.sp3), Background: c.side}
		},
		Children: []core.Node{core.Text{
			Content: "Ctrl+K 搜索   ↑↓ 选择   Enter 读全文   Esc 清空   Tab 切栏",
			StyleFunc: func() core.Style {
				return core.Style{FontSize: t.fsCaption, Color: colors(cx).muted}
			},
		}},
	}
}

// hitBatch 包一层指针：core.Signal 要求 comparable，而 []imdex.Hit 不是；
// 每次替换整个批次指针，比逐项深比较更省。
type hitBatch struct{ items []imdex.Hit }

// jdBatch 同理：core.Signal 要求 comparable，JD 结果里也有切片。
type jdBatch struct{ items []imdex.JDItem }

// reviewBatch tracks one GUI review session. Skipping advances without grading,
// matching the CLI review command's skip behavior.
type reviewBatch struct {
	cards   []imdex.Chunk
	index   int
	graded  int
	skipped int
}

func rootView(cx *core.Scope, store *workplaces.Store, state *core.Signal[*deckState], status, managerMessage *core.Signal[string], managePanel *core.Signal[bool], reload func([]string), s *deckState, initial string) core.Node {
	query := core.NewSignal(cx, initial)
	tag := core.NewSignal(cx, "")
	format := core.NewSignal(cx, "")
	fold := core.NewSignal(cx, true)
	// 正文匹配组置顶但默认折叠，点标题栏才展开。
	bodyOpen := core.NewSignal(cx, false)
	outline := core.NewSignal(cx, "")
	hits := core.NewSignal(cx, &hitBatch{})
	sel := core.NewSignal(cx, 0)
	viewMode := core.NewSignal(cx, "section")
	centerMode := core.NewSignal(cx, "search")
	jdText := core.NewSignal(cx, "")
	jdItems := core.NewSignal(cx, &jdBatch{})
	review := core.NewSignal(cx, &reviewBatch{})
	docSearch := textview.NewSearch(cx)
	docSearch.Open()

	// 列表引用给键盘流做滚动定位；搜索框引用给 Ctrl+K 聚焦。
	searchRef := &core.Ref{}
	titleRef := &core.Ref{}
	bodyRef := &core.Ref{}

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
		// 正文组是主分组：展开时优先选中正文命中，折叠时选中可见的标题命中。
		first := 0
		wantTitle := !bodyOpen.Get()
		for i, h := range res {
			if h.TitleMatch == wantTitle {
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

	// hitIndices 返回某一组在 hits.items 里的原始下标，两栏共用 sel。
	hitIndices := func(title bool) []int {
		hs := hits.Get().items
		out := make([]int, 0, len(hs))
		for i, h := range hs {
			if h.TitleMatch == title {
				out = append(out, i)
			}
		}
		return out
	}

	// moveSel 按显示顺序移动选中项：正文组展开时正文在前、标题在后；
	// 折叠时只在可见的标题组里走。KeyAlways 让上下键在搜索框里有焦点时也能选结果。
	moveSel := func(delta int) {
		if centerMode.Get() != "search" {
			return
		}
		hs := hits.Get().items
		if len(hs) == 0 {
			return
		}
		order := hitIndices(true)
		if bodyOpen.Get() {
			order = append(hitIndices(false), order...)
		}
		if len(order) == 0 {
			return
		}
		pos := 0
		for i, g := range order {
			if g == sel.Get() {
				pos = i
				break
			}
		}
		pos = max(0, min(len(order)-1, pos+delta))
		next := order[pos]
		sel.Set(next)
		outline.Set("")
		docSearch.SetQuery(pickHighlight(query.Get(), hs[next].Chunk.Body))
		if hs[next].TitleMatch {
			for i, g := range hitIndices(true) {
				if g == next {
					titleRef.ScrollToIndex(i, false)
					break
				}
			}
		} else {
			for i, g := range hitIndices(false) {
				if g == next {
					bodyRef.ScrollToIndex(i, false)
					break
				}
			}
		}
	}

	cx.OnKeyWith("mod+k", core.KeyOptions{When: core.KeyAlways}, func() { searchRef.Focus() })
	cx.OnKeyWith("up", core.KeyOptions{When: core.KeyAlways, Repeat: true}, func() { moveSel(-1) })
	cx.OnKeyWith("down", core.KeyOptions{When: core.KeyAlways, Repeat: true}, func() { moveSel(1) })
	cx.OnKeyWith("enter", core.KeyOptions{When: core.KeyAlways}, func() {
		if centerMode.Get() == "search" && len(hits.Get().items) > 0 {
			viewMode.Set("full")
		}
	})
	cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() {
		if centerMode.Get() == "search" {
			query.Set("")
			run("", tag.Get(), format.Get())
			searchRef.Focus()
		}
	})

	// 带了 -q 就先把首屏结果填好，省得每次启动都要手打一遍
	if strings.TrimSpace(initial) != "" {
		run(initial, "", "")
	}

	// 复习入口建立本次到期卡片快照，强化池优先；评分沿用共享的 review.json。
	db, _ := imdex.LoadReviews()
	reviewHint := core.NewSignal(cx, reviewHintText(db, time.Now()))
	refreshReviewHint := func() {
		current, _ := imdex.LoadReviews()
		reviewHint.Set(reviewHintText(current, time.Now()))
	}
	showReview := func() {
		current, _ := imdex.LoadReviews()
		review.Set(&reviewBatch{cards: dueReviewCards(s.chunks, current, time.Now())})
		centerMode.Set("review")
	}
	advanceReview := func(skipped bool) {
		current := review.Get()
		next := *current
		if skipped {
			next.skipped++
		} else {
			next.graded++
		}
		next.index++
		review.Set(&next)
	}
	gradeReview := func(grade imdex.Grade) {
		current := review.Get()
		if current.index < 0 || current.index >= len(current.cards) {
			return
		}
		db, err := imdex.LoadReviews()
		if err == nil {
			db.Mark(current.cards[current.index].Hash, grade, time.Now())
			err = db.Save()
		}
		if err != nil {
			status.Set("复习进度保存失败: " + err.Error())
			return
		}
		status.Set("")
		refreshReviewHint()
		advanceReview(false)
	}
	skipReview := func() { advanceReview(true) }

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

	onQuery := func(q string) {
		query.Set(q)
		run(q, tag.Get(), format.Get())
	}

	return core.View{
		Style: core.Style{Width: core.Pct(100), Height: core.Pct(100), Direction: core.Column},
		Children: []core.Node{
			topBar(cx, store, state, status, managerMessage, managePanel, reload, query, onQuery, searchRef),
			core.View{
				Style: core.Style{FlexGrow: 1, FlexShrink: 1, Width: core.Pct(100)},
				Children: []core.Node{core.View{
					Style: core.Style{Width: core.Pct(100), Height: core.Pct(100), Direction: core.Row},
					Children: []core.Node{
						sidePanel(cx, s.chunks, tag, centerMode, func(t string) {
							tag.Set(t)
							run(query.Get(), t, format.Get())
						}),
						core.Dynamic(func(cx *core.Scope) core.Node {
							if centerMode.Get() == "jd" {
								return jdPanel(cx, jdText, jdItems, onJD, onJDPick)
							}
							if centerMode.Get() == "review" {
								return reviewPanel(cx, review, gradeReview, skipReview, func() { centerMode.Set("search") })
							}
							return centerPanel(cx, query, format, fold, bodyOpen, hits, sel, outline,
								reviewHint, func(f string) {
									format.Set(f)
									run(query.Get(), tag.Get(), f)
								}, func() {
									fold.Set(!fold.Get())
									run(query.Get(), tag.Get(), format.Get())
								}, showReview, titleRef, bodyRef)
						}),
						detailPanel(cx, s.chunks, outline, viewMode, docSearch, hits, sel),
					},
				}},
			},
		},
	}
}

// topBar 把搜索框放在主位：左侧工作区选择器，中间大搜索框，右侧状态；
// 工作区的新建 / 添加文件夹收进「工作区管理」折叠面板，默认不占空间。
func topBar(cx *core.Scope, store *workplaces.Store, state *core.Signal[*deckState], status, managerMessage *core.Signal[string], manage *core.Signal[bool], reload func([]string), query *core.Signal[string], onQuery func(string), searchRef *core.Ref) core.Node {
	t := tokens(cx)
	newName := core.NewSignal(cx, "")
	renameName := core.NewSignal(cx, "")
	newRoot := core.NewSignal(cx, "")
	rootsVersion := core.NewSignal(cx, 0)
	active := core.NewSignal(cx, store.Active)
	chevron := core.NewAnimatedValue(cx, 0)
	if manage.Get() {
		chevron.Set(90)
	}
	ringOpacity := core.NewAnimatedValue(cx, 0)
	ringScale := core.NewAnimatedValue(cx, 1)

	configPanel := func(cx *core.Scope) core.Node {
		managerButton := func(id, label string, color core.Color, fn func()) core.Node {
			return core.View{
				TestID:  id,
				OnPress: func(core.PressEvent) { fn() },
				StyleFunc: func() core.Style {
					return interactive(core.Style{Padding: core.Symmetric(t.sp2, t.sp3+4),
						CornerRadius: t.rSm, Background: ui.Alpha(color, 0.16)}, t, false)
				},
				Children: []core.Node{core.Text{Content: label, StyleFunc: func() core.Style {
					return core.Style{FontSize: t.fsCaption, Color: color}
				}}},
			}
		}
		setError := func(action string, err error) {
			managerMessage.Set(action + "失败：" + err.Error())
		}
		setSuccess := func(message string) { managerMessage.Set(message) }
		loadActive := func() {
			if current := store.Current(); current != nil {
				active.Set(current.Name)
				reload(current.Roots)
			}
		}
		controlRow := func(field core.Node, actions ...core.Node) core.Node {
			children := []core.Node{core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0)}, Children: []core.Node{field}}}
			children = append(children, actions...)
			return core.View{Style: core.Style{Width: core.Pct(100), Direction: core.Row, Gap: t.sp2, AlignItems: core.AlignCenter}, Children: children}
		}
		return core.View{
			StyleFunc: func() core.Style {
				c := colors(cx)
				return core.Style{
					Width: core.Pct(100), Direction: core.Column, Gap: t.sp2,
					AlignItems: core.AlignStart, Background: c.side,
					Padding: core.Symmetric(t.sp3, t.sp3),
				}
			},
			Children: []core.Node{
				controlRow(ui.Input{TestID: "workspace-name-input", Value: newName.Get, OnChange: newName.Set, Placeholder: "新工作区名称"},
					managerButton("workspace-create", "新建", colors(cx).accent, func() {
						if err := store.Create(newName.Get(), nil); err != nil {
							setError("新建工作区", err)
							return
						}
						newName.Set("")
						setSuccess("工作区已创建并切换")
						loadActive()
						rootsVersion.Set(rootsVersion.Get() + 1)
					})),
				controlRow(ui.Input{TestID: "workspace-rename-input", Value: renameName.Get, OnChange: renameName.Set, Placeholder: "当前工作区的新名称"},
					managerButton("workspace-rename", "重命名", colors(cx).accent, func() {
						oldName := store.Active
						if err := store.Rename(oldName, renameName.Get()); err != nil {
							setError("重命名工作区", err)
							return
						}
						renameName.Set("")
						setSuccess("工作区已重命名")
						loadActive()
						rootsVersion.Set(rootsVersion.Get() + 1)
					}),
					managerButton("workspace-delete", "删除当前工作区", colors(cx).gap, func() {
						if err := store.Delete(store.Active); err != nil {
							setError("删除工作区", err)
							return
						}
						setSuccess("工作区已删除")
						loadActive()
						rootsVersion.Set(rootsVersion.Get() + 1)
					})),
				controlRow(ui.Input{TestID: "workspace-root-input", Value: newRoot.Get, OnChange: newRoot.Set, Placeholder: "添加文件夹路径（多个用 ; 隔开）"},
					managerButton("workspace-add-root", "添加目录", colors(cx).accent, func() {
						name := store.Active
						var roots []string
						for _, root := range strings.Split(newRoot.Get(), ";") {
							root = strings.TrimSpace(root)
							if root == "" {
								continue
							}
							info, err := os.Stat(root)
							if err != nil {
								setError("添加目录", fmt.Errorf("%s：%w", root, err))
								return
							}
							if !info.IsDir() {
								setError("添加目录", fmt.Errorf("%s 不是文件夹", root))
								return
							}
							roots = append(roots, root)
						}
						if len(roots) == 0 {
							setError("添加目录", os.ErrInvalid)
							return
						}
						for _, root := range roots {
							if err := store.AddRoot(name, root); err != nil {
								setError("添加目录", err)
								return
							}
						}
						newRoot.Set("")
						setSuccess("目录已添加；重复路径会自动忽略")
						loadActive()
						rootsVersion.Set(rootsVersion.Get() + 1)
					})),
				core.Text{ContentFunc: managerMessage.Get, StyleFunc: func() core.Style {
					return core.Style{FontSize: t.fsCaption, Color: colors(cx).warnText}
				}},
				core.Dynamic(func(cx *core.Scope) core.Node {
					_ = rootsVersion.Get()
					current := store.Current()
					if current == nil || len(current.Roots) == 0 {
						return core.Text{Content: "当前工作区还没有目录。", Style: core.Style{FontSize: t.fsCaption, Color: colors(cx).muted}}
					}
					rows := make([]core.Node, 0, len(current.Roots))
					for _, root := range current.Roots {
						root := root
						rows = append(rows, core.View{Style: core.Style{Width: core.Pct(100), Direction: core.Row, Gap: t.sp2, AlignItems: core.AlignCenter}, Children: []core.Node{
							core.Text{Content: root, Style: core.Style{FlexGrow: 1, FlexShrink: 1, FontSize: t.fsCaption, Color: colors(cx).muted}},
							managerButton("workspace-remove-root", "移除", colors(cx).gap, func() {
								if err := store.RemoveRoot(store.Active, root); err != nil {
									setError("移除目录", err)
									return
								}
								setSuccess("目录已移除")
								loadActive()
								rootsVersion.Set(rootsVersion.Get() + 1)
							}),
						}})
					}
					return core.View{Style: core.Style{Width: core.Pct(100), Direction: core.Column, Gap: t.sp1}, Children: rows}
				}),
			},
		}
	}

	return core.View{
		StyleFunc: func() core.Style {
			c := colors(cx)
			return core.Style{Width: core.Pct(100), Background: c.side}
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Width: core.Pct(100), Direction: core.Row, Gap: t.sp3 + 2,
					AlignItems: core.AlignCenter, Padding: core.Symmetric(t.sp3, t.sp3+4)},
				Children: []core.Node{
					core.View{Style: core.Style{Width: core.Pt(150)}, Children: []core.Node{ui.Select[string]{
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
						Style:       core.Style{Width: core.Pct(100), FontSize: t.fsMeta},
					}}},
					core.View{
						Style: core.Style{Position: core.Relative, FlexGrow: 1, FlexShrink: 1,
							FlexBasis: core.Pt(0), Height: core.Pt(34)},
						Children: []core.Node{
							// 聚焦光环只画在输入框外面，不参与布局；ui.Input 自身的
							// accent 描边仍在，光环是额外的一层淡入反馈。
							core.View{
								PointerEvents: core.PointerEventsNone,
								StyleFunc: func() core.Style {
									c := colors(cx)
									return core.Style{Position: core.Absolute,
										Left: core.Pt(-2), Top: core.Pt(-2), Right: core.Pt(-2), Bottom: core.Pt(-2),
										CornerRadius: t.rMd + 2, BorderWidth: 2,
										BorderColor: ui.Alpha(c.accent, 0.55),
										Animated:    &core.AnimatedStyle{Opacity: ringOpacity, Scale: ringScale}}
								},
							},
							ui.Input{
								Value: query.Get, OnChange: onQuery, Ref: searchRef, AutoFocus: true,
								OnFocus: func() {
									animateTiming(cx, ringOpacity, 1, uiTiming)
									animateTiming(cx, ringScale, 1.015, uiTiming)
								},
								OnBlur: func() {
									animateTiming(cx, ringOpacity, 0, uiTiming)
									animateTiming(cx, ringScale, 1, uiTiming)
								},
								Placeholder: "搜索：分布式事务 / GMP / Redis 持久化 …  \"精确短语\"  -排除  tag:标签  fmt:html",
								// 只覆盖表面与字号，不碰 BorderColor：ui.Input 自带的
								// 聚焦 accent 描边由此保留。
								StyleFunc: func() core.Style {
									return core.Style{Width: core.Pct(100), FontSize: t.fsTitle, Height: core.Pt(34),
										Background: colors(cx).surface, CornerRadius: t.rMd}
								},
							},
						},
					},
					core.Text{
						ContentFunc: status.Get,
						StyleFunc: func() core.Style {
							return core.Style{FontSize: t.fsCaption, Color: colors(cx).warnText}
						},
					},
					core.View{
						OnPress: func(core.PressEvent) {
							next := !manage.Get()
							// AnimateLayout 作用于紧随其后的提交；面板的出现/消失和
							// 顶栏重排都由平台在同一帧里过渡。
							if motionAllowed(cx) {
								cx.AnimateLayout(core.LayoutEaseInEaseOutPreset)
							}
							manage.Set(next)
							if next {
								animateTiming(cx, chevron, 90, uiTiming)
							} else {
								animateTiming(cx, chevron, 0, uiTiming)
							}
						},
						StyleFunc: func() core.Style {
							c := colors(cx)
							bg := ui.Alpha(c.text, 0.05)
							if manage.Get() {
								bg = c.picked
							}
							return interactive(core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: t.sp1,
								Padding:      core.Symmetric(t.sp2, t.sp2+5),
								CornerRadius: t.rSm, Background: bg}, t, manage.Get())
						},
						Children: []core.Node{
							core.Text{
								Content: "工作区管理",
								StyleFunc: func() core.Style {
									return core.Style{FontSize: t.fsCaption, Color: colors(cx).muted}
								},
							},
							core.View{
								PointerEvents: core.PointerEventsNone,
								Style:         core.Style{Width: core.Pt(12), Height: core.Pt(12)},
								StyleFunc: func() core.Style {
									return core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter,
										Animated: &core.AnimatedStyle{Rotate: chevron}}
								},
								Children: []core.Node{core.Text{
									Content: "›",
									StyleFunc: func() core.Style {
										return core.Style{FontSize: t.fsHero, Color: colors(cx).muted}
									},
								}},
							},
						},
					},
				},
			},
			core.Show{When: manage.Get, Then: configPanel},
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
	tk := tokens(cx)
	tags := topTags(chunks, 15)

	items := []core.Node{
		core.Text{
			Content: "工作模式",
			StyleFunc: func() core.Style {
				return core.Style{FontSize: tk.fsMeta, Color: colors(cx).muted, Padding: core.Symmetric(tk.sp3, tk.sp3)}
			},
		},
		modeButton(cx, "检索", "search", centerMode),
		modeButton(cx, "JD 匹配", "jd", centerMode),
		core.View{
			StyleFunc: func() core.Style {
				return core.Style{Height: core.Pt(1), Background: colors(cx).line, Margin: core.Symmetric(tk.sp2, tk.sp3)}
			},
		},
		core.Text{
			Content: "标签",
			StyleFunc: func() core.Style {
				return core.Style{FontSize: tk.fsMeta, Color: colors(cx).muted, Padding: core.Symmetric(tk.sp3, tk.sp3)}
			},
		},
		core.View{
			OnPress: func(core.PressEvent) { onPick("") },
			StyleFunc: func() core.Style {
				c := colors(cx)
				on := tag.Get() == ""
				bg := c.surface
				if on {
					bg = c.picked
				}
				return interactive(core.Style{Padding: core.Symmetric(tk.sp2, tk.sp3),
					CornerRadius: tk.rMd, Background: bg}, tk, on)
			},
			Children: []core.Node{core.Text{Content: "全部", StyleFunc: func() core.Style {
				c := colors(cx)
				fg := c.text
				if tag.Get() == "" {
					fg = c.accent
				}
				return core.Style{FontSize: tk.fsBody, Color: fg}
			}}},
		},
	}

	for _, name := range tags {
		items = append(items, core.View{
			OnPress: func(core.PressEvent) { onPick(name) },
			StyleFunc: func() core.Style {
				c := colors(cx)
				on := tag.Get() == name
				bg := c.surface
				if on {
					bg = c.picked
				}
				return interactive(core.Style{Padding: core.Symmetric(tk.sp2, tk.sp3),
					CornerRadius: tk.rMd, Background: bg}, tk, on)
			},
			Children: []core.Node{core.Text{
				ContentFunc: func() string { return name }, MaxLines: 1,
				StyleFunc: func() core.Style {
					c := colors(cx)
					fg := c.text
					if tag.Get() == name {
						fg = c.accent
					}
					return core.Style{FontSize: tk.fsBody, Color: fg}
				},
			}},
		})
	}

	return core.View{
		StyleFunc: func() core.Style {
			c := colors(cx)
			return core.Style{
				Width: core.Pt(sideWidth), Height: core.Pct(100),
				Background: c.side, Padding: core.All(tk.sp3 + 2), Gap: tk.sp1,
			}
		},
		Children: items,
	}
}

// modeButton 是左栏的工作模式切换：检索 / JD 匹配。
func modeButton(cx *core.Scope, label, key string, mode *core.Signal[string]) core.Node {
	tk := tokens(cx)
	return core.View{
		OnPress: func(core.PressEvent) { mode.Set(key) },
		StyleFunc: func() core.Style {
			c := colors(cx)
			on := mode.Get() == key
			bg := c.surface
			if on {
				bg = c.picked
			}
			return interactive(core.Style{Padding: core.Symmetric(tk.sp2, tk.sp3),
				CornerRadius: tk.rMd, Background: bg}, tk, on)
		},
		Children: []core.Node{core.Text{
			Content: label,
			StyleFunc: func() core.Style {
				c := colors(cx)
				fg := c.text
				if mode.Get() == key {
					fg = c.accent
				}
				return core.Style{FontSize: tk.fsBody, FontWeight: core.FontWeightSemibold, Color: fg}
			},
		}},
	}
}

// jdPanel 是中栏的 JD 匹配模式：粘贴 JD → 逐条命中矩阵 → 点条目看证据。
func jdPanel(cx *core.Scope, jdText *core.Signal[string], jdItems *core.Signal[*jdBatch], onJD func(string), onPick func(int)) core.Node {
	t := tokens(cx)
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
		StyleFunc: func() core.Style {
			return core.Style{
				FlexGrow: centerGrow, FlexShrink: 1, Height: core.Pct(100),
				Padding: core.All(t.sp4), Gap: t.sp3, Background: colors(cx).bg,
			}
		},
		Children: []core.Node{
			core.Text{
				Content: "JD 匹配",
				StyleFunc: func() core.Style {
					return core.Style{FontSize: t.fsHero, FontWeight: core.FontWeightSemibold, Color: colors(cx).text}
				},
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
				StyleFunc: func() core.Style {
					return interactive(core.Style{Padding: core.Symmetric(t.sp2, t.sp3),
						CornerRadius: t.rSm, Background: colors(cx).accent}, t, true)
				},
				Children: []core.Node{core.Text{
					Content: "开始匹配",
					StyleFunc: func() core.Style {
						return core.Style{FontSize: t.fsMeta, Color: colors(cx).accentText}
					},
				}},
			},
			core.Text{
				ContentFunc: summary,
				StyleFunc: func() core.Style {
					return core.Style{FontSize: t.fsMeta, Color: colors(cx).muted}
				},
			},
			core.View{
				Style: core.Style{FlexGrow: 1, Width: core.Pct(100)},
				Children: []core.Node{core.List{
					Count:         func() int { return len(jdItems.Get().items) },
					EstimatedSize: rowEstimate,
					Gap:           t.sp1,
					Key:           func(i int) any { return i },
					Empty:         emptyState(cx, "idle", "粘贴 JD 后点「开始匹配」"),
					Row: func(cx *core.Scope, row core.ListRow) core.Node {
						return jdRow(cx, jdItems, onPick, row.Index())
					},
				}},
			},
		},
	}
}

// jdRow 是命中矩阵里的一条：判定色标 + 要求 + 证据位置。
func jdRow(cx *core.Scope, items *core.Signal[*jdBatch], onPick func(int), i int) core.Node {
	t := tokens(cx)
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
			return colors(cx).muted
		}
		c := colors(cx)
		switch all[i].Verdict {
		case imdex.JDHard:
			return c.hard
		case imdex.JDGap:
			return c.gap
		default:
			return c.weak
		}
	}

	return core.View{
		OnPress: func(core.PressEvent) { onPick(i) },
		StyleFunc: func() core.Style {
			return interactive(core.Style{Padding: core.Symmetric(t.sp2, t.sp3), CornerRadius: t.rMd,
				Gap: t.sp1, Background: colors(cx).surface}, t, false)
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: t.sp2},
				Children: []core.Node{
					core.View{StyleFunc: func() core.Style {
						return core.Style{Padding: core.Symmetric(t.sp1, t.sp2+2), CornerRadius: t.rSm,
							Background: ui.Alpha(badgeColor(), 0.14)}
					}, Children: []core.Node{core.Text{ContentFunc: verdict, StyleFunc: func() core.Style {
						return core.Style{FontSize: t.fsCaption, FontWeight: core.FontWeightSemibold, Color: badgeColor()}
					}}}},
					core.Text{ContentFunc: text, MaxLines: 2, Style: core.Style{
						FontSize: t.fsBody, Color: colors(cx).text, LineHeight: 18,
					}},
				},
			},
			core.Text{ContentFunc: where, MaxLines: 1, StyleFunc: func() core.Style {
				return core.Style{FontSize: t.fsCaption, FontFamily: core.FontMonospace, Color: colors(cx).muted}
			}},
		},
	}
}

func reviewHintText(db *imdex.ReviewDB, now time.Time) string {
	if db == nil {
		return "今日复习 0 张 · 强化池 0 张"
	}
	sum := db.Summarize(now)
	return fmt.Sprintf("今日复习 %d 张 · 强化池 %d 张", sum.Due, sum.Weak)
}

func dueReviewCards(chunks []imdex.Chunk, db *imdex.ReviewDB, now time.Time) []imdex.Chunk {
	if db == nil {
		return nil
	}
	var weak, regular []imdex.Chunk
	for _, c := range chunks {
		st := db.States[c.Hash]
		if st == nil || st.Due > now.Unix() {
			continue
		}
		if db.Weak[c.Hash] {
			weak = append(weak, c)
		} else {
			regular = append(regular, c)
		}
	}
	return append(weak, regular...)
}

func reviewPanel(cx *core.Scope, session *core.Signal[*reviewBatch], grade func(imdex.Grade), skip, close func()) core.Node {
	t, c := tokens(cx), colors(cx)
	current := func() *reviewBatch { return session.Get() }
	finished := func() bool { return current().index >= len(current().cards) }
	card := func() imdex.Chunk {
		r := current()
		if r.index < 0 || r.index >= len(r.cards) {
			return imdex.Chunk{}
		}
		return r.cards[r.index]
	}
	button := func(id, label string, action func(), color core.Color) core.Node {
		return core.View{
			TestID:  id,
			OnPress: func(core.PressEvent) { action() },
			StyleFunc: func() core.Style {
				return interactive(core.Style{Padding: core.Symmetric(t.sp3, t.sp4), CornerRadius: t.rMd,
					Background: ui.Alpha(color, 0.16)}, t, false)
			},
			Children: []core.Node{core.Text{Content: label, StyleFunc: func() core.Style {
				return core.Style{FontSize: t.fsBody, FontWeight: core.FontWeightSemibold, Color: color}
			}}},
		}
	}
	return core.View{
		StyleFunc: func() core.Style {
			return core.Style{FlexGrow: centerGrow, FlexShrink: 1, Height: core.Pct(100),
				Padding: core.All(t.sp4), Gap: t.sp3, Background: c.bg}
		},
		Children: []core.Node{
			core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: t.sp3}, Children: []core.Node{
				core.Text{Content: "复习", Style: core.Style{FontSize: t.fsHero, FontWeight: core.FontWeightSemibold, Color: c.text}},
				core.Text{ContentFunc: func() string {
					r := current()
					if len(r.cards) == 0 {
						return ""
					}
					return fmt.Sprintf("%d / %d", min(r.index+1, len(r.cards)), len(r.cards))
				}, Style: core.Style{FontSize: t.fsMeta, Color: c.muted}},
			}},
			core.Show{When: finished, Then: func(cx *core.Scope) core.Node {
				r := current()
				message := "今天没有到期的卡片。"
				if len(r.cards) > 0 {
					message = fmt.Sprintf("本轮完成：已评分 %d 张 · 跳过 %d 张", r.graded, r.skipped)
				}
				return core.View{Style: core.Style{FlexGrow: 1, Width: core.Pct(100), Direction: core.Column,
					AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: t.sp4}, Children: []core.Node{
					core.Text{Content: "复习完成", Style: core.Style{FontSize: t.fsHero, FontWeight: core.FontWeightSemibold, Color: c.text}},
					core.Text{Content: message, Style: core.Style{FontSize: t.fsBody, Color: c.muted}},
					button("review-close", "返回检索", close, c.accent),
				}}
			}, Else: func(cx *core.Scope) core.Node {
				r := current()
				return core.View{Style: core.Style{FlexGrow: 1, Width: core.Pct(100), Direction: core.Column,
					Gap: t.sp3, Background: c.surface, Padding: core.All(t.sp4), CornerRadius: t.rLg}, Children: []core.Node{
					core.Text{TestID: "review-section", ContentFunc: func() string { return card().Section }, MaxLines: 3, Style: core.Style{FontSize: t.fsTitle, FontWeight: core.FontWeightSemibold, Color: c.text}},
					core.Text{ContentFunc: func() string {
						item := card()
						if item.Line > 0 {
							return fmt.Sprintf("%s:%d", item.Path, item.Line)
						}
						return item.Path
					}, Style: core.Style{FontSize: t.fsCaption, FontFamily: core.FontMonospace, Color: c.muted}},
					core.Scroll{Style: core.Style{FlexGrow: 1, Width: core.Pct(100)}, Children: []core.Node{
						core.Text{TestID: "review-body", ContentFunc: func() string { return card().Body }, Style: core.Style{FontSize: t.fsBody, Color: c.text, LineHeight: 21, Width: core.Pct(100)}},
					}},
					core.Text{Content: func() string {
						return fmt.Sprintf("已评分 %d · 已跳过 %d", r.graded, r.skipped)
					}(), Style: core.Style{FontSize: t.fsCaption, Color: c.muted}},
					core.View{Style: core.Style{Direction: core.Row, Gap: t.sp2, AlignItems: core.AlignCenter, Wrap: core.Wrap}, Children: []core.Node{
						button("review-again", "Again · 不会", func() { grade(imdex.Again) }, c.gap),
						button("review-hard", "Hard · 模糊", func() { grade(imdex.Hard) }, c.weak),
						button("review-good", "Good · 会了", func() { grade(imdex.Good) }, c.hard),
						button("review-skip", "Skip · 跳过", skip, c.muted),
					}},
				}}
			}},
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

// centerPanel 是中栏：格式筛选、复习提示、标题命中 / 正文命中上下两栏。
// 搜索框已在顶栏，这里只负责结果。两栏共用 sel，点任意一条都会送进右栏。
func centerPanel(cx *core.Scope, query, format *core.Signal[string], fold, bodyOpen *core.Signal[bool], hits *core.Signal[*hitBatch], sel *core.Signal[int], outline *core.Signal[string], reviewHint *core.Signal[string], onFormat func(string), onFold func(), onReview func(), titleRef, bodyRef *core.Ref) core.Node {
	t := tokens(cx)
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
	resultList := func(title bool, grow float32, ref *core.Ref, emptyKind, empty string) core.Node {
		// 指示条只有一枚：绝对定位在滚动内容里，Y 由 Spring 驱动，
		// 颜色由 Interpolate 从透明渐变到 accent，选中行变化不重建卡片。
		y := core.NewAnimatedValue(cx, 0)
		visible := core.NewAnimatedValue(cx, 0)
		tone := core.NewAnimatedValue(cx, 0)
		c0 := colors(cx)
		barColor := core.Interpolate(tone, core.Interpolation{
			Input:  []float64{0, 1},
			Colors: []core.Color{ui.Alpha(c0.accent, 0), c0.accent},
		})
		rowOf := func() int {
			is := indices(title)
			target := sel.Get()
			for i, orig := range is {
				if orig == target {
					return i
				}
			}
			return -1
		}
		last := -1
		cx.Effect(func() {
			row := rowOf()
			if row < 0 {
				if last >= 0 {
					animateTiming(cx, visible, 0, uiTiming)
					animateTiming(cx, tone, 0, uiTiming)
				}
				last = -1
				return
			}
			to := float64(row) * (float64(rowHeight) + float64(t.sp1))
			if last < 0 || !motionAllowed(cx) {
				y.Set(to)
				visible.Set(1)
				tone.Set(1)
			} else if row != last {
				animateSpring(cx, y, to, rowSpring)
				animateTiming(cx, visible, 1, uiTiming)
				animateTiming(cx, tone, 1, uiTiming)
			} else {
				y.Set(to)
			}
			last = row
		})
		bar := core.View{
			PointerEvents: core.PointerEventsNone,
			StyleFunc: func() core.Style {
				return core.Style{Position: core.Absolute, Left: core.Pt(0), Top: core.Pt(4),
					Width: core.Pt(3), Height: core.Pt(rowHeight - 8), CornerRadius: 2,
					Animated: &core.AnimatedStyle{TranslateY: y, Opacity: visible, Background: barColor}}
			},
		}

		return core.Scroll{
			Style: core.Style{
				FlexGrow: grow, FlexShrink: 1, FlexBasis: core.Pt(0), Width: core.Pct(100),
				CornerRadius: t.rMd,
			},
			StyleFunc: func() core.Style {
				c := colors(cx)
				bg := c.bg
				if title {
					bg = ui.Alpha(c.accent, 0.045)
				}
				return core.Style{Background: bg}
			},
			Children: []core.Node{core.View{
				Style: core.Style{Position: core.Relative, Width: core.Pct(100)},
				Children: []core.Node{bar, core.List{
					Viewport:      core.ListViewportParent,
					Ref:           ref,
					Count:         func() int { return len(indices(title)) },
					EstimatedSize: rowEstimate,
					Gap:           t.sp1,
					Key: func(i int) any {
						is := indices(title)
						if i < 0 || i >= len(is) {
							return i
						}
						return rowKey(hits.Get().items, is[i])
					},
					Empty: emptyState(cx, emptyKind, empty),
					Row: func(cx *core.Scope, row core.ListRow) core.Node {
						is := indices(title)
						i := row.Index()
						if i < 0 || i >= len(is) {
							return core.Text{Content: ""}
						}
						return hitRow(cx, hits, sel, outline, is[i])
					},
				}},
			}},
		}
	}

	bodyEmpty := func() (string, string) {
		if strings.TrimSpace(query.Get()) == "" {
			return "idle", "在上方输入关键词开始检索"
		}
		if format.Get() == "doc" {
			return "doc", "旧版 .doc 暂不支持解析，请先转成 .docx"
		}
		return "none", "没有正文命中，换个说法或格式试试"
	}
	emptyKind, emptyMsg := bodyEmpty()

	// 正文组是主分组，但默认只显示这一行标题；点它才把列表放出来。
	bodyChevron := core.NewAnimatedValue(cx, 0)
	bodyHeader := core.View{
		OnPress: func(core.PressEvent) {
			next := !bodyOpen.Get()
			if motionAllowed(cx) {
				cx.AnimateLayout(core.LayoutEaseInEaseOutPreset)
			}
			bodyOpen.Set(next)
			if next {
				animateTiming(cx, bodyChevron, 90, uiTiming)
			} else {
				animateTiming(cx, bodyChevron, 0, uiTiming)
			}
		},
		StyleFunc: func() core.Style {
			c := colors(cx)
			bg := ui.Alpha(c.accent, 0.045)
			if bodyOpen.Get() {
				bg = c.picked
			}
			return interactive(core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: t.sp1,
				Padding: core.Symmetric(t.sp1, t.sp2), CornerRadius: t.rSm, Background: bg}, t, bodyOpen.Get())
		},
		Children: []core.Node{
			core.Text{
				ContentFunc: func() string {
					return fmt.Sprintf("正文匹配 · %d 条（优先看）", len(indices(false)))
				},
				StyleFunc: func() core.Style {
					c := colors(cx)
					fg := c.muted
					if bodyOpen.Get() {
						fg = c.accent
					}
					return core.Style{FontSize: t.fsMeta, Color: fg}
				},
			},
			core.View{
				PointerEvents: core.PointerEventsNone,
				Style:         core.Style{Width: core.Pt(12), Height: core.Pt(12)},
				StyleFunc: func() core.Style {
					return core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter,
						Animated: &core.AnimatedStyle{Rotate: bodyChevron}}
				},
				Children: []core.Node{core.Text{
					Content: "›",
					StyleFunc: func() core.Style {
						return core.Style{FontSize: t.fsHero, Color: colors(cx).muted}
					},
				}},
			},
		},
	}

	return core.View{
		StyleFunc: func() core.Style {
			return core.Style{
				FlexGrow: centerGrow, FlexShrink: 1, Height: core.Pct(100),
				Padding: core.All(t.sp4), Gap: t.sp3, Background: colors(cx).bg,
			}
		},
		Children: []core.Node{
			formatSwitch(cx, format, fold, onFormat, onFold),
			core.Text{
				ContentFunc: func() string {
					t, b := len(indices(true)), len(indices(false))
					if t+b == 0 {
						return " "
					}
					return fmt.Sprintf("标题 %d · 正文 %d", t, b)
				},
				StyleFunc: func() core.Style {
					return core.Style{FontSize: t.fsMeta, Color: colors(cx).muted}
				},
			},
			core.View{
				TestID:  "review-entry",
				OnPress: func(core.PressEvent) { onReview() },
				StyleFunc: func() core.Style {
					return interactive(core.Style{Padding: core.Symmetric(t.sp2, t.sp3),
						CornerRadius: t.rSm, Background: colors(cx).warnBg}, t, false)
				},
				Children: []core.Node{core.Text{
					ContentFunc: reviewHint.Get,
					StyleFunc: func() core.Style {
						return core.Style{FontSize: t.fsCaption, Color: colors(cx).warnText}
					},
				}},
			},
			bodyHeader,
			core.Show{When: bodyOpen.Get, Then: func(cx *core.Scope) core.Node {
				return resultList(false, 2, bodyRef, emptyKind, emptyMsg)
			}},
			core.Text{
				ContentFunc: func() string {
					return fmt.Sprintf("标题匹配 · %d 条（次要）", len(indices(true)))
				},
				StyleFunc: func() core.Style {
					return core.Style{FontSize: t.fsMeta, Color: colors(cx).muted, Padding: core.Symmetric(t.sp1, t.sp2)}
				},
			},
			resultList(true, 3, titleRef, "none", "没有标题匹配，看上面正文命中"),
		},
	}
}

type chipOption struct{ key, label string }

// slideChips 是一组等宽 chip，选中底色是一枚滑动胶囊：位置和宽度都由
// 布局测量得出，位移交给原生动画图的 TranslateX。减少动效时直接落值。
func slideChips(cx *core.Scope, opts []chipOption, selected func() int, onPick func(int), prefix string, fill bool) core.Node {
	t := tokens(cx)
	n := len(opts)
	gap := float64(t.sp2)
	x := core.NewAnimatedValue(cx, 0)
	width := core.NewSignal(cx, core.Points(0))
	last := -1

	cx.Effect(func() {
		w := float64(width.Get())
		if w <= 0 {
			return
		}
		idx := selected()
		cell := (w - gap*float64(n-1)) / float64(n)
		to := 0.0
		if idx > 0 {
			to = float64(idx) * (cell + gap)
		}
		if idx != last {
			if last < 0 {
				x.Set(to)
			} else {
				animateSpring(cx, x, to, chipSpring)
			}
			last = idx
			return
		}
		x.Set(to)
	})

	cellWidth := func() float64 {
		w := float64(width.Get())
		if w <= 0 {
			return 0
		}
		return (w - gap*float64(n-1)) / float64(n)
	}
	pill := core.View{
		PointerEvents: core.PointerEventsNone,
		StyleFunc: func() core.Style {
			return core.Style{Position: core.Absolute, Left: core.Pt(0), Top: core.Pt(0),
				Width: core.Pt(core.Points(cellWidth())), Height: core.Pct(100),
				CornerRadius: t.rMd, Background: colors(cx).picked,
				Animated: &core.AnimatedStyle{TranslateX: x}}
		},
	}
	children := []core.Node{pill}
	for i, o := range opts {
		idx, opt := i, o
		children = append(children, core.View{
			TestID:  prefix + opt.key,
			OnPress: func(core.PressEvent) { onPick(idx) },
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter,
				JustifyContent: core.JustifyCenter, Padding: core.Symmetric(t.sp2, t.sp2+5),
				CornerRadius: t.rMd},
			StyleFunc: func() core.Style { return interactive(core.Style{}, t, false) },
			Children: []core.Node{core.Text{
				Content: opt.label,
				StyleFunc: func() core.Style {
					c := colors(cx)
					fg := c.muted
					if selected() == idx {
						fg = c.accent
					}
					return core.Style{FontSize: t.fsCaption, Color: fg}
				},
			}},
		})
	}
	style := core.Style{Position: core.Relative, Display: core.DisplayGrid,
		GridTemplateColumns: core.GridTracks(fmt.Sprintf("repeat(%d, minmax(0, 1fr))", n)),
		Gap:                 t.sp2}
	if fill {
		style.Width = core.Pct(100)
	}
	return core.View{
		OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) },
		Style:    style,
		Children: children,
	}
}

// formatSwitch 是中栏的格式筛选：全部 / md / html / docx / doc，外加折叠开关。
func formatSwitch(cx *core.Scope, format *core.Signal[string], fold *core.Signal[bool], onPick func(string), onFold func()) core.Node {
	t := tokens(cx)
	opts := []chipOption{{"", "全部"}, {"md", "md"}, {"html", "html"}, {"docx", "docx"}, {"doc", "doc"}}
	chips := slideChips(cx, opts, func() int {
		v := format.Get()
		for i, o := range opts {
			if o.key == v {
				return i
			}
		}
		return 0
	}, func(i int) { onPick(opts[i].key) }, "fmt-", true)

	foldChip := core.View{
		OnPress: func(core.PressEvent) { onFold() },
		StyleFunc: func() core.Style {
			c := colors(cx)
			bg := c.side
			if fold.Get() {
				bg = c.picked
			}
			return interactive(core.Style{Padding: core.Symmetric(t.sp2, t.sp2+5),
				CornerRadius: t.rSm, Background: bg}, t, fold.Get())
		},
		Children: []core.Node{core.Text{
			ContentFunc: func() string {
				if fold.Get() {
					return "折叠 2/篇"
				}
				return "展开全部"
			},
			StyleFunc: func() core.Style {
				return core.Style{FontSize: t.fsCaption, Color: colors(cx).muted}
			},
		}},
	}
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: t.sp2},
		Children: []core.Node{chips, foldChip}}
}

func rowKey(hs []imdex.Hit, i int) any {
	if i < 0 || i >= len(hs) {
		return i
	}
	return hs[i].Chunk.Hash
}

// hitRow 是结果卡片：格式徽标 + 加重标题 + 弱化摘要 + 等宽路径。
// 行高固定，左侧选中指示条由所属列表统一绘制并用动画滑到选中行。
func hitRow(cx *core.Scope, hits *core.Signal[*hitBatch], sel *core.Signal[int], outline *core.Signal[string], i int) core.Node {
	t := tokens(cx)
	pick := func() {
		hs := hits.Get().items
		if i >= 0 && i < len(hs) {
			outline.Set("")
			sel.Set(i)
		}
	}
	chunk := func() *imdex.Chunk {
		hs := hits.Get().items
		if i < 0 || i >= len(hs) {
			return nil
		}
		return &hs[i].Chunk
	}
	label := func() string {
		if c := chunk(); c != nil {
			return c.Section
		}
		return ""
	}
	formatLabel := func() string {
		if c := chunk(); c != nil && c.Format != "" {
			return strings.ToUpper(c.Format)
		}
		return "TXT"
	}
	snippet := func() string {
		if c := chunk(); c != nil {
			return truncate(strings.Join(strings.Fields(c.Body), " "), 48)
		}
		return ""
	}
	where := func() string {
		if c := chunk(); c != nil {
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
			c := colors(cx)
			return interactive(core.Style{
				Direction: core.Row, AlignItems: core.AlignStretch, Gap: t.sp2,
				Height: core.Pt(rowHeight), Padding: core.Symmetric(t.sp2, t.sp3),
				CornerRadius: t.rMd, Background: c.surface,
			}, t, sel.Get() == i)
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Direction: core.Column, FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), Gap: t.sp1},
				Children: []core.Node{
					core.View{
						Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: t.sp2},
						Children: []core.Node{
							core.View{
								StyleFunc: func() core.Style {
									fg := colors(cx).muted
									if ch := chunk(); ch != nil {
										fg = t.chip[ch.Format]
									}
									return core.Style{Padding: core.Symmetric(t.sp1, t.sp2+2),
										CornerRadius: t.rSm, Background: ui.Alpha(fg, 0.14)}
								},
								Children: []core.Node{core.Text{
									ContentFunc: formatLabel, MaxLines: 1,
									StyleFunc: func() core.Style {
										fg := colors(cx).muted
										if ch := chunk(); ch != nil {
											fg = t.chip[ch.Format]
										}
										return core.Style{FontSize: t.fsCaption, FontWeight: core.FontWeightSemibold, Color: fg}
									},
								}},
							},
							core.Text{
								ContentFunc: label, MaxLines: 1,
								Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0)},
								StyleFunc: func() core.Style {
									c := colors(cx)
									fg := c.text
									if sel.Get() == i {
										fg = c.accent
									}
									return core.Style{FontSize: t.fsBody, FontWeight: core.FontWeightSemibold,
										Color: fg, LineHeight: 18}
								},
							},
						},
					},
					core.Text{ContentFunc: snippet, MaxLines: 1, Style: core.Style{
						FontSize: t.fsCaption, Color: colors(cx).muted,
					}},
					core.Text{ContentFunc: where, MaxLines: 1, Style: core.Style{
						FontSize: t.fsCaption, FontFamily: core.FontMonospace, Color: colors(cx).accent,
					}},
				},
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
				Content: "← 在上方搜索并点一条结果",
				StyleFunc: func() core.Style {
					return core.Style{FontSize: 13, Color: colors(cx).muted, Width: core.Pct(100)}
				},
			}
		}

		common := textview.TextView{
			Search:      search,
			Selectable:  true,
			Highlighter: highlight.New(cx),
			Styles: textview.Styles{
				textview.PartSearch:         {Background: colors(cx).searchHit},
				textview.PartSearchSelected: {Background: colors(cx).accent},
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
					StyleFunc: func() core.Style {
						return core.Style{FontSize: 13, Color: colors(cx).muted, Width: core.Pct(100)}
					},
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
		StyleFunc: func() core.Style {
			return core.Style{
				Width: core.Pct(37), Height: core.Pct(100),
				Padding: core.All(18), Gap: 6, Background: colors(cx).side,
			}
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
				StyleFunc: func() core.Style {
					return core.Style{FontSize: 16, Color: colors(cx).text, LineHeight: 24, Width: core.Pct(100)}
				},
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
				StyleFunc: func() core.Style {
					return core.Style{FontSize: 11, Color: colors(cx).accent, Width: core.Pct(100)}
				},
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
				StyleFunc: func() core.Style {
					return core.Style{FontSize: 11, Color: colors(cx).muted, Width: core.Pct(100)}
				},
			},
			modeSwitch(cx, mode),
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
				StyleFunc: func() core.Style {
					return core.Style{Height: core.Pt(1), Background: colors(cx).line}
				},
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
func modeSwitch(cx *core.Scope, mode *core.Signal[string]) core.Node {
	opts := []chipOption{{"section", "小节"}, {"full", "全文"}, {"html", "HTML"}}
	return slideChips(cx, opts, func() int {
		v := mode.Get()
		for i, o := range opts {
			if o.key == v {
				return i
			}
		}
		return 0
	}, func(i int) { mode.Set(opts[i].key) }, "mode-", false)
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
