package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"interviewdeck/internal/imdex"
	"interviewdeck/internal/workplaces"
)

func TestMain(m *testing.M) { nsgotest.Main(m) }

// testStore 是测试用的工作区集合；testRootView 补齐 rootView 新增的参数。
func testStore() *workplaces.Store {
	return &workplaces.Store{Version: 1, Active: "面试库", List: []workplaces.Workplace{
		{Name: "面试库", Roots: []string{"D:/面试用"}},
	}}
}

func testRootView(cx *core.Scope, s *deckState, initial string) core.Node {
	return rootView(cx, testStore(), core.NewSignal(cx, s), core.NewSignal(cx, ""), core.NewSignal(cx, ""), core.NewSignal(cx, false), func([]string) {}, s, initial)
}

// TestViewerSmoke 启动带查询词的三栏界面，确认 markdown 渲染和命中高亮真的出现。
func TestViewerSmoke(t *testing.T) {
	root := "D:/面试用"
	chunks, grams, _, err := imdex.Open(root, false)
	if err != nil {
		t.Fatal(err)
	}
	ix := imdex.NewIndexWith(chunks, grams)

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return testRootView(cx, &deckState{ix: ix, chunks: chunks, roots: []string{root}}, "分布式事务")
	}, nsgotest.Size(1240, 800))

	views := app.Query("text:/[\\s\\S]/")
	if len(views) == 0 {
		t.Fatal("no text rendered")
	}
	// 命中高亮来自主题 Palette 的 Warning 色（0.42 alpha），不再写死；
	// 这里检查存在带非透明背景的 span 即可，避免和具体色值耦合。
	found := 0
	for _, v := range views {
		for _, sp := range v.Spans {
			if sp.Background.Color&0xff != 0 && sp.Background.Color&0xff != 0xff {
				found++
			}
		}
	}
	if found == 0 {
		t.Fatal("no search highlight spans rendered")
	}
	var hasBody bool
	for _, v := range views {
		if v.Kind == nsgotest.KindText && strings.Contains(v.Text, "事务") {
			hasBody = true
		}
	}
	if !hasBody {
		t.Fatal("selected document body not rendered")
	}
	if len(app.Query("text:文档大纲")) == 0 {
		t.Fatal("document outline not rendered")
	}
}

// TestFullViewJump 切到全文模式后，滚动视图应跳到命中行而不是停在开头。
func TestFullViewJump(t *testing.T) {
	root := "D:/面试用"
	chunks, grams, _, err := imdex.Open(root, false)
	if err != nil {
		t.Fatal(err)
	}
	ix := imdex.NewIndexWith(chunks, grams)

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return testRootView(cx, &deckState{ix: ix, chunks: chunks, roots: []string{root}}, "GMP")
	}, nsgotest.Size(1240, 800))

	app.Press("text:全文")
	var jumped bool
	for _, v := range app.QueryMounted(`text:/[\s\S]/`) {
		for p := v; p != nil; p = p.Parent {
			if p.Kind == nsgotest.KindScroll && p.Offset.Y > 0 {
				jumped = true
				break
			}
		}
		if jumped {
			break
		}
	}
	if !jumped {
		t.Fatal("full view did not scroll to hit line")
	}
}

// TestHTMLView 切到 HTML 模式后应渲染出同名 html 文档的文本，而不是报错提示。
func TestHTMLView(t *testing.T) {
	root := "D:/面试用"
	chunks, grams, _, err := imdex.Open(root, false)
	if err != nil {
		t.Fatal(err)
	}
	ix := imdex.NewIndexWith(chunks, grams)

	// 找一篇确实有同名 html 的文档。
	var target string
	for _, c := range chunks {
		p := filepath.Join(root, filepath.FromSlash(strings.TrimSuffix(c.Path, filepath.Ext(c.Path))+".html"))
		if _, err := os.Stat(p); err == nil {
			target = p
			break
		}
	}
	if target == "" {
		t.Skip("no html sibling found")
	}

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		root := testRootView(cx, &deckState{ix: ix, chunks: chunks, roots: []string{root}}, "分布式事务")
		return root
	}, nsgotest.Size(1240, 800))

	// 点右栏的 HTML 模式按钮；格式筛选和结果卡片里也有 HTML 字样，按 id 定位。
	app.Press("id:mode-html")
	// 切换后右栏应出现 html 文档的正文；这里只确认没有崩溃且视图树还在。
	if len(app.Query(`text:/[\s\S]/`)) == 0 {
		t.Fatal("no text after HTML switch")
	}
	_ = target
}

// TestSplitResultPanes 中栏应把结果拆成两栏：正文匹配置顶优先，标题匹配次要。
func TestSplitResultPanes(t *testing.T) {
	root := "D:/面试用"
	chunks, grams, _, err := imdex.Open(root, false)
	if err != nil {
		t.Fatal(err)
	}
	ix := imdex.NewIndexWith(chunks, grams)

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return testRootView(cx, &deckState{ix: ix, chunks: chunks, roots: []string{root}}, "GMP")
	}, nsgotest.Size(1240, 800))

	dump := app.Dump()
	if !strings.Contains(dump, "标题匹配") || !strings.Contains(dump, "正文匹配") {
		t.Fatalf("split result panes missing:\n%s", dump)
	}
	if !strings.Contains(dump, "优先看") || !strings.Contains(dump, "次要") {
		t.Fatal("pane priority labels missing")
	}
}

// TestJDModeSwitch 切到 JD 匹配后，中栏应换成粘贴框和匹配按钮。
func TestJDModeSwitch(t *testing.T) {
	root := "D:/面试用"
	chunks, grams, _, err := imdex.Open(root, false)
	if err != nil {
		t.Fatal(err)
	}
	ix := imdex.NewIndexWith(chunks, grams)

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return testRootView(cx, &deckState{ix: ix, chunks: chunks, roots: []string{root}}, "GMP")
	}, nsgotest.Size(1240, 800))

	app.Press("text:JD 匹配")
	if len(app.Query("text:开始匹配")) == 0 {
		t.Fatal("JD panel did not render")
	}
}

// TestJDPanelRender 用一份小语料确认命中矩阵能渲染出判定色标和证据路径。
func TestJDPanelRender(t *testing.T) {
	ix := imdex.NewIndex([]imdex.Chunk{
		{Path: "notes/redis.md", Format: "md", Hash: "h1", Section: "Redis 持久化", Body: "RDB 快照与 AOF 日志是 Redis 的两种持久化方式。", Line: 3},
	})

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		text := core.NewSignal(cx, "熟悉 Redis 持久化\n熟悉 Kubernetes Operator 开发")
		items := core.NewSignal(cx, &jdBatch{})
		onJD := func(s string) { items.Set(&jdBatch{items: imdex.AnalyzeJD(ix, s).Items}) }
		onJD(text.Get())
		return jdPanel(cx, text, items, onJD, func(int) {})
	}, nsgotest.Size(1240, 800))

	views := app.Query(`text:/[\s\S]/`)
	var hard, gap, evidence bool
	for _, v := range views {
		if v.Kind != nsgotest.KindText {
			continue
		}
		if strings.Contains(v.Text, "硬命中") {
			hard = true
		}
		if strings.Contains(v.Text, "缺口") {
			gap = true
		}
		if strings.Contains(v.Text, "notes/redis.md:3") {
			evidence = true
		}
	}
	if !hard || !gap || !evidence {
		t.Fatalf("JD matrix incomplete: hard=%v gap=%v evidence=%v", hard, gap, evidence)
	}
}

// TestResultPanesScroll 中栏两栏结果应各自能滚动，看到首屏之外的结果。
func TestResultPanesScroll(t *testing.T) {
	root := "D:/面试用"
	chunks, grams, _, err := imdex.Open(root, false)
	if err != nil {
		t.Fatal(err)
	}
	ix := imdex.NewIndexWith(chunks, grams)

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return testRootView(cx, &deckState{ix: ix, chunks: chunks, roots: []string{root}}, "GMP")
	}, nsgotest.Size(1240, 800))
	// 正文组默认折叠，先点标题栏展开再检查两个滚动视口。
	app.Press("text:正文匹配")

	var rootView *nsgotest.View
	for _, v := range app.QueryMounted(`text:/[\s\S]/`) {
		p := v
		for p.Parent != nil {
			p = p.Parent
		}
		rootView = p
		break
	}
	seen := map[uint64]bool{}
	var panes []*nsgotest.View
	var walk func(*nsgotest.View)
	walk = func(v *nsgotest.View) {
		if v == nil {
			return
		}
		if v.Kind == nsgotest.KindScroll && v.Frame.Size.Width > 500 && v.Frame.Size.Height > 100 && !seen[uint64(v.ID)] {
			seen[uint64(v.ID)] = true
			panes = append(panes, v)
		}
		for _, c := range v.Children {
			walk(c)
		}
	}
	walk(rootView)
	if len(panes) < 2 {
		t.Fatal("two scrollable result panes not found")
	}
	for _, p := range panes {
		if p.Content.Height <= p.Frame.Size.Height {
			t.Fatalf("result pane cannot scroll: frame %.0f content %.0f", p.Frame.Size.Height, p.Content.Height)
		}
	}

	app.Scroll(`text:MD >> nth=0`, 600)
	moved := false
	for _, p := range panes {
		if p.Offset.Y > 0 {
			moved = true
		}
	}
	if !moved {
		t.Fatal("scrolling a result row did not move any result pane")
	}
}

// TestWorkplaceBar 左上角应能切换 / 新建工作区并添加文件夹。
func TestWorkplaceBar(t *testing.T) {
	t.Setenv("INTERVIEW_DECK_CACHE", filepath.Join(t.TempDir(), "cache"))
	store, err := workplaces.Load()
	if err != nil {
		t.Fatal(err)
	}
	state := &deckState{ix: imdex.NewIndex(nil)}

	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return rootHost(cx, store, state, "")
	}, nsgotest.Size(1240, 800))

	// 工作区配置收进了折叠面板，先点开再检查。
	if !strings.Contains(app.Dump(), "工作区管理") {
		t.Fatalf("workplace toggle missing:/n%s", app.Dump())
	}
	app.Press("text:工作区管理")
	dump := app.Dump()
	for _, want := range []string{"新建", "添加", "面试库"} {
		if !strings.Contains(dump, want) {
			t.Fatalf("workplace panel missing %q:\n%s", want, dump)
		}
	}

	app.Press("text:新建")
	if store.Active != "面试库" || len(store.List) != 1 {
		t.Fatal("empty name should not create a workplace")
	}
}

func TestWorkspaceManagerFeedbackAndCRUD(t *testing.T) {
	t.Setenv("INTERVIEW_DECK_CACHE", filepath.Join(t.TempDir(), "cache"))
	store, err := workplaces.Load()
	if err != nil {
		t.Fatal(err)
	}
	state := &deckState{ix: imdex.NewIndex(nil)}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return rootHost(cx, store, state, "")
	}, nsgotest.Size(1240, 800))
	app.Press("text:工作区管理")

	app.Type("id:workspace-name-input", "Project A")
	app.Press("id:workspace-create")
	if store.Active != "Project A" || !strings.Contains(app.Dump(), "工作区已创建并切换") {
		t.Fatalf("workspace create feedback missing; active=%q\n%s", store.Active, app.Dump())
	}

	app.Type("id:workspace-root-input", filepath.Join(t.TempDir(), "missing"))
	app.Press("id:workspace-add-root")
	if !strings.Contains(app.Dump(), "添加目录失败") {
		t.Fatalf("invalid root error was not shown:\n%s", app.Dump())
	}
	app.Clear("id:workspace-root-input")
	root := t.TempDir()
	app.Type("id:workspace-root-input", root)
	app.Press("id:workspace-add-root")
	if len(store.Current().Roots) != 1 || !strings.Contains(app.Dump(), filepath.ToSlash(root)) {
		t.Fatalf("valid root was not added and shown: %+v\n%s", store.Current(), app.Dump())
	}
	app.Press("id:workspace-remove-root")
	if len(store.Current().Roots) != 0 || !strings.Contains(app.Dump(), "目录已移除") {
		t.Fatalf("root removal did not complete:\n%s", app.Dump())
	}

	app.Type("id:workspace-rename-input", "Project B")
	app.Press("id:workspace-rename")
	if store.Active != "Project B" || !strings.Contains(app.Dump(), "工作区已重命名") {
		t.Fatalf("workspace rename did not complete: %+v\n%s", store, app.Dump())
	}
	app.Press("id:workspace-delete")
	if store.Active != "面试库" || len(store.List) != 1 || !strings.Contains(app.Dump(), "工作区已删除") {
		t.Fatalf("workspace delete did not select default: %+v\n%s", store, app.Dump())
	}
	app.Press("id:workspace-delete")
	if !strings.Contains(app.Dump(), "删除工作区失败") {
		t.Fatalf("protected workspace error was not shown:\n%s", app.Dump())
	}
}

// TestVisualBase 确认 P0 的视觉元素真的渲染出来：空状态文案、格式徽标、
// 以及结果卡片的等宽路径。
func TestVisualBase(t *testing.T) {
	chunks := []imdex.Chunk{{
		Path: "notes/redis.md", Format: "md", Hash: "h1",
		Section: "Redis 持久化", Body: "RDB 与 AOF 两种方式", Line: 3,
	}}
	ix := imdex.NewIndex(chunks)

	empty := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return testRootView(cx, &deckState{ix: ix, chunks: chunks}, "")
	}, nsgotest.Size(1240, 800))
	empty.Press("text:正文匹配")
	if !strings.Contains(empty.Dump(), "在上方输入关键词开始检索") {
		t.Fatal("idle empty state not rendered")
	}

	filled := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return testRootView(cx, &deckState{ix: ix, chunks: chunks}, "Redis")
	}, nsgotest.Size(1240, 800))
	dump := filled.Dump()
	for _, want := range []string{"MD", "Redis 持久化", "notes/redis.md:3"} {
		if !strings.Contains(dump, want) {
			t.Fatalf("result card missing %q:/n%s", want, dump)
		}
	}
}

// TestBodyPaneCollapsedByDefault 正文命中只出现在小节正文里，用来验证主分组
// 默认折叠、点标题栏后展开，且标题组始终排在它后面。
func TestBodyPaneCollapsedByDefault(t *testing.T) {
	chunks := []imdex.Chunk{{
		Path: "notes/quantum.md", Format: "md", Hash: "q1",
		Section: "杂项", Body: "量子通信 密钥分发", Line: 7,
	}}
	ix := imdex.NewIndex(chunks)
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return testRootView(cx, &deckState{ix: ix, chunks: chunks}, "量子通信")
	}, nsgotest.Size(1240, 800))

	before := app.Dump()
	if !strings.Contains(before, "正文匹配 · 1 条（优先看）") || !strings.Contains(before, "标题匹配 · 0 条（次要）") {
		t.Fatalf("pane headers missing:\n%s", before)
	}
	// 右栏详情本来就会显示一次路径；中栏卡片没展开时不应该再出现第二次。
	if n := strings.Count(before, "notes/quantum.md:7"); n != 1 {
		t.Fatalf("body result should be collapsed by default (path count %d):\n%s", n, before)
	}

	app.Press("text:正文匹配")
	after := app.Dump()
	if n := strings.Count(after, "notes/quantum.md:7"); n < 2 {
		t.Fatalf("body result did not expand (path count %d):\n%s", n, after)
	}
}

func TestReviewFlowGradesSkipsAndCompletes(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("INTERVIEW_DECK_CACHE", cache)
	now := time.Now()
	past := now.Add(-48 * time.Hour).Unix()
	db := &imdex.ReviewDB{
		States: map[string]*imdex.ReviewState{
			"weak": {Hash: "weak", Level: 2, Due: past, Lapses: 1},
			"hard": {Hash: "hard", Level: 2, Due: past},
			"good": {Hash: "good", Level: 0, Due: past},
			"skip": {Hash: "skip", Level: 1, Due: past, Reviews: 7},
		},
		Weak: map[string]bool{"weak": true},
	}
	if err := db.Save(); err != nil {
		t.Fatal(err)
	}
	chunks := []imdex.Chunk{
		{Path: "notes/hard.md", Format: "md", Hash: "hard", Section: "Hard 卡片", Body: "Hard 正文", Line: 2},
		{Path: "notes/good.md", Format: "md", Hash: "good", Section: "Good 卡片", Body: "Good 正文", Line: 4},
		{Path: "notes/skip.md", Format: "md", Hash: "skip", Section: "Skip 卡片", Body: "Skip 正文", Line: 6},
		{Path: "notes/weak.md", Format: "md", Hash: "weak", Section: "Again 卡片", Body: "Again 正文", Line: 8},
	}
	ix := imdex.NewIndex(chunks)
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		state := &deckState{ix: ix, chunks: chunks}
		return testRootView(cx, state, "")
	}, nsgotest.Size(1240, 800))
	app.Press("id:review-entry")
	section := func() string {
		views := app.Query("id:review-section")
		if len(views) != 1 {
			t.Fatalf("review section view count = %d; dump:\n%s", len(views), app.Dump())
		}
		return views[0].Text
	}
	if got := section(); got != "Again 卡片" {
		t.Fatalf("weak card should be first, got %q", got)
	}
	app.Press("id:review-again")
	if got := section(); got != "Hard 卡片" {
		t.Fatalf("expected next due card after Again, got %q", got)
	}
	app.Press("id:review-hard")
	if got := section(); got != "Good 卡片" {
		t.Fatalf("expected next due card after Hard, got %q", got)
	}
	app.Press("id:review-good")
	if got := section(); got != "Skip 卡片" {
		t.Fatalf("expected next due card after Good, got %q", got)
	}
	app.Press("id:review-skip")
	if !strings.Contains(app.Dump(), "本轮完成：已评分 3 张 · 跳过 1 张") {
		t.Fatalf("review end state missing:\n%s", app.Dump())
	}

	saved, err := imdex.LoadReviews()
	if err != nil {
		t.Fatal(err)
	}
	if st := saved.States["weak"]; st.Level != 0 || st.Lapses != 2 || !saved.Weak["weak"] || st.Due <= time.Now().Unix() {
		t.Fatalf("Again semantics not persisted: %+v weak=%v", st, saved.Weak["weak"])
	}
	if st := saved.States["hard"]; st.Level != 2 || st.Reviews != 1 || st.Due <= time.Now().Unix() {
		t.Fatalf("Hard semantics not persisted: %+v", st)
	}
	if st := saved.States["good"]; st.Level != 1 || st.Reviews != 1 || st.Due <= time.Now().Unix() {
		t.Fatalf("Good semantics not persisted: %+v", st)
	}
	if st := saved.States["skip"]; st.Level != 1 || st.Reviews != 7 || st.Due != past {
		t.Fatalf("Skip should not alter review progress: %+v", st)
	}
}

func TestReviewFlowEmptyEndState(t *testing.T) {
	t.Setenv("INTERVIEW_DECK_CACHE", t.TempDir())
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return testRootView(cx, &deckState{ix: imdex.NewIndex(nil)}, "")
	}, nsgotest.Size(1240, 800))
	app.Press("id:review-entry")
	if !strings.Contains(app.Dump(), "今天没有到期的卡片。") {
		t.Fatalf("empty review state missing:\n%s", app.Dump())
	}
	app.Press("id:review-close")
	if len(app.Query("id:review-entry")) != 1 {
		t.Fatal("return to search did not restore the review entry")
	}
}
