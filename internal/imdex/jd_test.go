package imdex

import (
	"strings"
	"testing"
)

func testJDIndex() *Index {
	chunks := []Chunk{
		{Path: "notes/go.md", Format: "md", Section: "GMP 调度器", Body: "Go 的 GMP 模型里，P 是处理器，G 是协程，M 是线程。调度器负责在它们之间做负载均衡。"},
		{Path: "notes/redis.md", Format: "md", Section: "Redis 持久化", Body: "Redis 持久化有 RDB 快照和 AOF 日志两种方式，生产环境通常混合使用。"},
		{Path: "notes/kafka.md", Format: "md", Section: "Kafka 分区模型", Body: "Topic 下的 Partition 是并行度单位，通过副本机制保证高可用。"},
	}
	return NewIndex(chunks)
}

func TestAnalyzeJD(t *testing.T) {
	ix := testJDIndex()
	jd := "岗位职责：负责后端开发\n" +
		"1. 精通 Go 语言，熟悉 GMP 调度器\n" +
		"2. 熟悉 Redis 持久化\n" +
		"3. 熟悉 Kubernetes Operator 开发\n"

	rep := AnalyzeJD(ix, jd)
	if len(rep.Items) != 3 {
		t.Fatalf("want 3 requirement lines, got %d: %+v", len(rep.Items), rep.Items)
	}
	if rep.Items[0].Verdict != JDHard {
		t.Errorf("Go/GMP item = %s, want 硬命中 (score %.2f cov %.2f)", rep.Items[0].Verdict, rep.Items[0].Score, rep.Items[0].Coverage)
	}
	if rep.Items[1].Verdict != JDHard {
		t.Errorf("Redis item = %s, want 硬命中 (score %.2f cov %.2f)", rep.Items[1].Verdict, rep.Items[1].Score, rep.Items[1].Coverage)
	}
	if rep.Items[2].Verdict != JDGap {
		t.Errorf("Kubernetes item = %s, want 缺口", rep.Items[2].Verdict)
	}
	if len(rep.Items[2].Absent) == 0 {
		t.Error("gap item should list keywords absent from the corpus")
	}
	if rep.Hard != 2 || rep.Gap != 1 {
		t.Errorf("counts = hard %d weak %d gap %d", rep.Hard, rep.Weak, rep.Gap)
	}
}

func TestJDReportMarkdown(t *testing.T) {
	rep := AnalyzeJD(testJDIndex(), "熟悉 Redis 持久化\n熟悉 Kubernetes Operator 开发")
	out := rep.Markdown()
	for _, want := range []string{"硬命中", "缺口", "| # | 判定 |", "notes/redis.md"} {
		if !strings.Contains(out, want) {
			t.Errorf("markdown missing %q:\n%s", want, out)
		}
	}
}

func TestJDIndexExcludesMeta(t *testing.T) {
	ix := NewIndex([]Chunk{
		{Path: "notes/go.md", Format: "md", Section: "GMP", Body: "Go 的协程调度"},
		{Path: "26面试/06_分公司材料/某公司JD.md", Format: "md", Section: "岗位要求", Body: "熟悉 Kubernetes Operator 开发"},
	})
	jdix := JDIndex(ix)
	if jdix.Len() != 1 {
		t.Fatalf("JD index should drop meta docs, got %d chunks", jdix.Len())
	}
	if len(jdix.grams["kubernetes"]) != 0 {
		t.Error("JD-only term should not be in the JD index")
	}
}

func TestJDShotPhrase(t *testing.T) {
	// bigram 打分的好处：JD 写「分布式事务」，笔记只写「事务」也能对上。
	ix := NewIndex([]Chunk{{
		Path: "notes/tx.md", Format: "md", Section: "事务", Body: "事务的 ACID 特性与隔离级别，讨论的是并发写入时如何保证一致性。",
	}})
	rep := AnalyzeJD(ix, "熟悉分布式事务")
	if len(rep.Items) != 1 {
		t.Fatalf("want 1 item, got %d", len(rep.Items))
	}
	if rep.Items[0].Hit == nil {
		t.Fatal("partial phrase should still produce evidence")
	}
}
