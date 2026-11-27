package imdex

import "testing"

// TestTitleMatchSplit 验证标题命中与正文命中的判定口径：
// 小节标题算标题，文档标题也算，精确短语整体出现在标题里同样算。
func TestTitleMatchSplit(t *testing.T) {
	chunks := []Chunk{
		{Path: "a.md", Format: "md", DocTitle: "调度笔记", Section: "GMP 模型", Body: "正文只写了调度流程。", Hash: "a", Line: 1},
		{Path: "b.md", Format: "md", DocTitle: "笔记", Section: "并发", Body: "GMP 是 Go 的调度模型。", Hash: "b", Line: 1},
		{Path: "c.md", Format: "md", DocTitle: "GMP 源码", Section: "源码阅读", Body: "这里讲调度队列。", Hash: "c", Line: 1},
	}
	ix := NewIndex(chunks)

	hits := ix.Search("GMP", 10)
	if len(hits) != 3 {
		t.Fatalf("want 3 hits, got %d", len(hits))
	}
	got := map[string]bool{}
	for _, h := range hits {
		got[h.Chunk.Path] = h.TitleMatch
	}
	if !got["a.md"] {
		t.Error("section title hit should be TitleMatch")
	}
	if got["b.md"] {
		t.Error("body-only hit should not be TitleMatch")
	}
	if !got["c.md"] {
		t.Error("document title hit should be TitleMatch")
	}

	// 短语整体写在标题里，哪怕拆开的词元没同时出现在小节标题中。
	phrase := ix.Search(`"GMP 源码"`, 10)
	found := false
	for _, h := range phrase {
		if h.Chunk.Path == "c.md" && h.TitleMatch {
			found = true
		}
	}
	if !found {
		t.Error("phrase in document title should be TitleMatch")
	}
}
