package imdex

import (
	"testing"
	"time"
)

func TestParseQueryAndSearch(t *testing.T) {
	chunks := []Chunk{
		{Path: "a/事务.md", Format: "md", Section: "分布式事务", Body: "两阶段提交与补偿事务", Tags: []string{"a", "中间件"}},
		{Path: "b/事务.md", Format: "md", Section: "本地事务", Body: "单机 ACID", Tags: []string{"b"}},
		{Path: "c/事务.html", Format: "html", Section: "分布式事务", Body: "三阶段提交", Tags: []string{"a"}},
	}
	ix := NewIndex(chunks)

	tests := []struct {
		name  string
		query string
		want  int
		path  string
	}{
		{"精确短语", `"补偿事务"`, 1, "a/事务.md"},
		{"排除", `事务 -本地`, 2, ""},
		{"标签", `事务 tag:中间件`, 1, "a/事务.md"},
		{"路径", `事务 path:c/`, 1, "c/事务.html"},
		{"格式", `事务 fmt:html`, 1, "c/事务.html"},
		{"字段与排除叠加", `事务 tag:a -三阶段`, 1, "a/事务.md"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hits := ix.Search(tc.query, 0)
			if len(hits) != tc.want {
				t.Fatalf("got %d hits, want %d: %+v", len(hits), tc.want, hits)
			}
			if tc.path != "" && hits[0].Chunk.Path != tc.path {
				t.Fatalf("got %s, want %s", hits[0].Chunk.Path, tc.path)
			}
		})
	}
}

func TestFoldByDoc(t *testing.T) {
	hits := []Hit{
		{Chunk: Chunk{Path: "a.md"}}, {Chunk: Chunk{Path: "a.md"}}, {Chunk: Chunk{Path: "a.md"}},
		{Chunk: Chunk{Path: "b.md"}}, {Chunk: Chunk{Path: "b.md"}},
	}
	got := FoldByDoc(hits, 2)
	if len(got) != 4 {
		t.Fatalf("got %d hits, want 4: %+v", len(got), got)
	}
	if got[0].Chunk.Path != "a.md" || got[2].Chunk.Path != "b.md" {
		t.Fatalf("order changed: %+v", got)
	}
}

func TestWeakPool(t *testing.T) {
	db := &ReviewDB{States: map[string]*ReviewState{}, Weak: map[string]bool{}}
	now := time.Now()
	db.Mark("h1", Again, now)
	if !db.Weak["h1"] || db.Summarize(now).Weak != 1 {
		t.Fatal("again should enter weak pool")
	}
	db.Mark("h1", Good, now)
	db.Mark("h1", Good, now)
	db.Mark("h1", Good, now)
	if db.Weak["h1"] || db.Summarize(now).Weak != 0 {
		t.Fatal("level 3 should graduate from weak pool")
	}
}
