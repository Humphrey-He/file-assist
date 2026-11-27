package imdex

import (
	"strings"
	"testing"
	"time"
)

func testChunks(titles, sections, bodies []string) []Chunk {
	out := make([]Chunk, len(titles))
	for i := range titles {
		out[i] = buildChunk("dir/doc"+string(rune('a'+i))+".md", titles[i], sections[i], bodies[i], 1)
	}
	return out
}

func TestSynonymExpansion(t *testing.T) {
	chunks := testChunks(
		[]string{"分布式事务", "缓存设计"},
		[]string{"事务一致性", "缓存淘汰"},
		[]string{"用 Transaction 保证原子性", "Redis 做 LRU 缓存"},
	)
	ix := NewIndex(chunks)

	hits := ix.Search("transaction", 5)
	if len(hits) == 0 {
		t.Fatal("同义词扩展后没有命中")
	}
	if !strings.Contains(hits[0].Chunk.DocTitle, "事务") {
		t.Fatalf("搜 transaction 应扩回「事务」，实际首条=%q", hits[0].Chunk.DocTitle)
	}

	hits = ix.Search("缓存", 5)
	if len(hits) == 0 || hits[0].Chunk.Section != "缓存淘汰" {
		t.Fatalf("搜「缓存」应命中缓存文档，实际=%+v", hits)
	}
}

func TestTypoExpansion(t *testing.T) {
	chunks := testChunks(
		[]string{"Redis 持久化"},
		[]string{"RDB 与 AOF"},
		[]string{"Redis 用 RDB 和 AOF 两种持久化方式"},
	)
	ix := NewIndex(chunks)
	hits := ix.Search("rdis", 5)
	if len(hits) == 0 {
		t.Fatal("拼写变体 rdis 未能召回 redis")
	}
	if hits[0].Score <= 0 {
		t.Fatalf("扩展词命中应该有分数，实际 %v", hits[0].Score)
	}
}

func TestExpandRequiresExistingTerm(t *testing.T) {
	ix := NewIndex(testChunks([]string{"缓存"}, []string{"设计"}, []string{"缓存设计细节"}))
	exps := ix.expand([]string{"完全不存在的词"})
	if len(exps) != 0 {
		t.Fatalf("索引里不存在的扩展词不应返回：%+v", exps)
	}
}

func TestReviewBoostRanksWeakFirst(t *testing.T) {
	body := strings.Repeat("调度 GMP 模型 协程 调度 GMP 模型 协程。", 4)
	chunks := testChunks(
		[]string{"GMP 模型一", "GMP 模型二", "GMP 模型三"},
		[]string{"调度原理一", "调度原理二", "调度原理三"},
		[]string{body, body, body},
	)
	ix := NewIndex(chunks)
	base := ix.Search("gmp", 3)
	if len(base) != 3 {
		t.Fatalf("应有 3 条命中，实际 %d", len(base))
	}

	db := &ReviewDB{
		Version: reviewVersion,
		States:  map[string]*ReviewState{},
		Weak:    map[string]bool{chunks[2].Hash: true},
	}
	db.Mark(chunks[2].Hash, Again, time.Now())
	ix.ApplyReview(db)
	boosted := ix.Search("gmp", 3)
	if boosted[0].Chunk.Hash != chunks[2].Hash {
		t.Fatalf("强化池卡片应排第一，实际首条=%q", boosted[0].Chunk.Section)
	}
}

func TestReviewBoostOnlyRaisesBounded(t *testing.T) {
	rb := &ReviewBoost{
		weakHash: map[string]bool{"h": true},
		dueHash:  map[string]bool{"h": true},
		postings: map[int32]float64{1: 1.0},
	}
	if got := rb.score(1, "h"); got > 0.64 {
		t.Fatalf("复习加权上限应封顶 0.64，实际 %v", got)
	}
}
