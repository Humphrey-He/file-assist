package imdex

import (
	"strings"
	"testing"
)

func TestSplitKeepsLongSectionTailSearchable(t *testing.T) {
	body := strings.Repeat("汉字", 1500) + " UNIQUE_TAILMARKER"
	source := "# 文档标题\n\n## 长小节\n" + body
	chunks := Split("notes/long.md", source)
	if len(chunks) < 2 {
		t.Fatalf("3000+ rune section should produce multiple chunks, got %d", len(chunks))
	}
	var joined strings.Builder
	for _, c := range chunks {
		if c.DocTitle != "文档标题" || c.Section != "长小节" || c.Path != "notes/long.md" || c.Format != "md" {
			t.Fatalf("chunk metadata lost during split: %+v", c)
		}
		if runeLen(c.Body) > maxSectionRunes {
			t.Fatalf("chunk exceeds %d runes: %d", maxSectionRunes, runeLen(c.Body))
		}
		if c.Line != 4 {
			t.Fatalf("chunk line = %d, want 4", c.Line)
		}
		joined.WriteString(c.Body)
	}
	if !strings.Contains(joined.String(), "UNIQUE_TAILMARKER") {
		t.Fatal("tail content was lost while splitting the section")
	}
	if hits := NewIndex(chunks).Search("UNIQUE_TAILMARKER", 5); len(hits) == 0 {
		t.Fatal("tail marker is not searchable")
	}
}

func TestSplitLongSectionAtParagraphsWithoutLosingContent(t *testing.T) {
	body := strings.Repeat("第一段的内容。", 500) + "\n\n" + strings.Repeat("第二段内容。", 500) + "\n\n尾部保留标记"
	chunks := Split("long.md", "## 大节\n"+body)
	if len(chunks) < 2 {
		t.Fatalf("long section should be split, got %d chunk(s)", len(chunks))
	}
	var joined strings.Builder
	for _, c := range chunks {
		joined.WriteString(c.Body)
	}
	if !strings.Contains(joined.String(), "尾部保留标记") {
		t.Fatal("last paragraph was discarded")
	}
	if len(NewIndex(chunks).Search("尾部保留", 5)) == 0 {
		t.Fatal("last paragraph is not searchable")
	}
}
