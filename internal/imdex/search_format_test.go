package imdex

import "testing"

func TestSearchFormat(t *testing.T) {
	chunks := []Chunk{
		{Path: "a.md", Format: "md", Section: "事务", Body: "分布式事务"},
		{Path: "b.html", Format: "html", Section: "事务", Body: "分布式事务"},
		{Path: "c.docx", Format: "docx", Section: "事务", Body: "分布式事务"},
	}
	ix := NewIndex(chunks)

	if got := len(ix.SearchFormat("事务", 10, "")); got != 3 {
		t.Fatalf("all formats: got %d hits, want 3", got)
	}
	for _, f := range []string{"md", "html", "docx"} {
		hits := ix.SearchFormat("事务", 10, f)
		if len(hits) != 1 || hits[0].Chunk.Format != f {
			t.Fatalf("format %s: got %+v", f, hits)
		}
	}
	if got := ix.SearchFormat("事务", 10, "doc"); len(got) != 0 {
		t.Fatalf("unsupported doc format should be empty, got %d", len(got))
	}
}
