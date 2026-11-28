package imdex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func watchFixture(t *testing.T) (string, string, []Chunk, map[string][]int32, Stats) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("INTERVIEW_DECK_CACHE", filepath.Join(dir, "cache"))
	file := filepath.Join(dir, "note.md")
	body := "# 笔记\n\n## 旧时代\n\n" + strings.Repeat("旧时代的内容在这里。", 12)
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	opts := Options{Roots: []string{dir}, SkipDirs: DefaultSkipDirs}
	chunks, st, err := Load(opts)
	if err != nil {
		t.Fatal(err)
	}
	return dir, file, chunks, NewIndex(chunks).Grams(), st
}

func TestWatcherPicksUpEdit(t *testing.T) {
	dir, file, chunks, grams, st := watchFixture(t)
	updates := make(chan *Index, 4)
	w, err := NewWatcherWith([]string{dir}, chunks, grams, st, func(ix *Index) { updates <- ix })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	if got := len(w.Index().Search("量子通信", 5)); got != 0 {
		t.Fatalf("初始不该有「量子通信」，实际 %d 条", got)
	}

	body := "# 笔记\n\n## 量子通信\n\n" + strings.Repeat("量子通信的内容在这里。", 12)
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	var ix *Index
	select {
	case ix = <-updates:
	case <-time.After(8 * time.Second):
		t.Fatal("文件修改后没有收到索引更新回调")
	}
	if got := len(ix.Search("量子通信", 5)); got == 0 {
		t.Fatal("增量更新后搜不到新内容")
	}
	if got := len(ix.Search("旧时代", 5)); got != 0 {
		t.Fatalf("旧块应已失效，实际仍命中 %d 条", got)
	}

	// 增量结果要写回缓存，下次启动直接命中，不再全量重建。
	if _, _, loaded, err := Open(dir, false); err != nil || !loaded.Cached {
		t.Fatalf("增量更新后缓存未命中: cached=%v err=%v", loaded.Cached, err)
	}
}

func TestWatcherPicksUpNewFile(t *testing.T) {
	dir, _, chunks, grams, st := watchFixture(t)
	type update struct {
		ix *Index
		st Stats
	}
	updates := make(chan update, 4)
	w, err := NewWatcherWithStats([]string{dir}, chunks, grams, st, func(ix *Index, st Stats) { updates <- update{ix, st} })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	newFile := filepath.Join(dir, "added.md")
	body := "# 新增\n\n## 独立概念\n\n" + strings.Repeat("独立概念的正文内容。", 12)
	if err := os.WriteFile(newFile, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-updates:
		if len(got.ix.Search("独立概念", 5)) == 0 {
			t.Fatal("新增文件没有被索引")
		}
		if got.st.Files != 2 || got.st.Indexed != 2 || got.st.Chunks != 2 || got.st.Duplicates != 0 {
			t.Fatalf("incremental callback returned stale stats: %+v", got.st)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("新增文件后没有收到索引更新回调")
	}
}

func TestWatcherSameContentEditKeepsDocument(t *testing.T) {
	dir, file, chunks, grams, st := watchFixture(t)
	w, err := NewWatcherWith([]string{dir}, chunks, grams, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	content, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, content, 0o644); err != nil {
		t.Fatal(err)
	}
	changedAt := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(file, changedAt, changedAt); err != nil {
		t.Fatal(err)
	}
	w.refresh()
	if got := len(w.Index().Search("旧时代", 5)); got == 0 {
		t.Fatal("editing without changing content removed its existing chunks")
	}
}

func TestWatcherDeduplicatesAddedWholeDocument(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("INTERVIEW_DECK_CACHE", filepath.Join(dir, "cache"))
	body := "# Duplicate\n\n## Shared\n\n" + strings.Repeat("WHOLE_DOCUMENT_DUPLICATE ", 8)
	if err := os.WriteFile(filepath.Join(dir, "a.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	chunks, grams, st, err := Open(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	w, err := NewWatcherWith([]string{dir}, chunks, grams, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := os.WriteFile(filepath.Join(dir, "b.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	w.refresh()
	if got := len(w.Index().Search("WHOLE_DOCUMENT_DUPLICATE", 10)); got != 1 {
		t.Fatalf("duplicate whole document should have one indexed copy, got %d", got)
	}
	cache, err := LoadCache(cacheKey([]string{dir}))
	if err != nil {
		t.Fatal(err)
	}
	if len(cache.Documents) != 2 {
		t.Fatalf("cache should retain metadata for both source files, got %d", len(cache.Documents))
	}
}

func TestWatcherMatchesFullLoadCanonicalDocumentOrder(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("INTERVIEW_DECK_CACHE", filepath.Join(dir, "cache"))
	body := "# Same document\n\n## Shared section\n\n" + strings.Repeat("CANONICAL_PATH_MARKER ", 8)
	if err := os.WriteFile(filepath.Join(dir, "z.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	chunks, grams, st, err := Open(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	w, err := NewWatcherWith([]string{dir}, chunks, grams, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := os.WriteFile(filepath.Join(dir, "a.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	w.refresh()
	got := w.Index().Search(`"CANONICAL_PATH_MARKER"`, 5)
	if len(got) != 1 || got[0].Chunk.Path != "a.md" {
		t.Fatalf("incremental canonical source should match lexical full-load order, got %+v", got)
	}
}

func TestWatcherPromotesDuplicateWhenCanonicalDocumentChanges(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("INTERVIEW_DECK_CACHE", filepath.Join(dir, "cache"))
	old := "# Shared\n\n## Original\n\n" + strings.Repeat("OLD_DUPLICATE_CONTENT ", 8)
	if err := os.WriteFile(filepath.Join(dir, "a.md"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.md"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	chunks, grams, st, err := Open(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if st.Indexed != 1 || st.Duplicates != 1 {
		t.Fatalf("fixture should start with one canonical and one duplicate: %+v", st)
	}
	w, err := NewWatcherWith([]string{dir}, chunks, grams, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	updated := "# Changed\n\n## New\n\n" + strings.Repeat("NEW_CANONICAL_CONTENT ", 8)
	file := filepath.Join(dir, "a.md")
	if err := os.WriteFile(file, []byte(updated), 0o644); err != nil {
		t.Fatal(err)
	}
	changedAt := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(file, changedAt, changedAt); err != nil {
		t.Fatal(err)
	}
	w.refresh()
	ix := w.Index()
	if len(ix.Search("NEW_CANONICAL_CONTENT", 5)) == 0 || len(ix.Search("OLD_DUPLICATE_CONTENT", 5)) == 0 {
		t.Fatal("full-load-equivalent result should include edited document and promoted duplicate")
	}
	if w.st.Indexed != 2 || w.st.Duplicates != 0 {
		t.Fatalf("stats did not reflect duplicate promotion: %+v", w.st)
	}
}

func TestWatcherPromotesDuplicateWhenCanonicalDocumentIsDeleted(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("INTERVIEW_DECK_CACHE", filepath.Join(dir, "cache"))
	body := "# Retained copy\n\n## Shared section\n\n" + strings.Repeat("PROMOTED_AFTER_DELETE ", 8)
	first := filepath.Join(dir, "a.md")
	if err := os.WriteFile(first, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	chunks, grams, st, err := Open(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	w, err := NewWatcherWith([]string{dir}, chunks, grams, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	w.refresh()
	got := w.Index().Search("PROMOTED_AFTER_DELETE", 5)
	if len(got) == 0 || got[0].Chunk.Path != "b.md" {
		t.Fatalf("remaining duplicate was not promoted after deletion: %+v", got)
	}
}

func TestWatcherPrefersMarkdownWhenAddedBesideIndexedHTML(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("INTERVIEW_DECK_CACHE", filepath.Join(dir, "cache"))
	html := "<html><body><h1>HTML title</h1><h2>HTML section</h2><p>HTML_ONLY_SOURCE_MARKER " + strings.Repeat("html content ", 8) + "</p></body></html>"
	if err := os.WriteFile(filepath.Join(dir, "note.html"), []byte(html), 0o644); err != nil {
		t.Fatal(err)
	}
	chunks, grams, st, err := Open(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	w, err := NewWatcherWith([]string{dir}, chunks, grams, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	markdown := "# Markdown title\n\n## Canonical section\n\n" + strings.Repeat("MARKDOWN_SOURCE_MARKER canonical markdown content. ", 8)
	if err := os.WriteFile(filepath.Join(dir, "note.md"), []byte(markdown), 0o644); err != nil {
		t.Fatal(err)
	}
	w.refresh()
	ix := w.Index()
	if len(ix.Search(`"HTML_ONLY_SOURCE_MARKER"`, 5)) != 0 {
		t.Fatal("sibling HTML should be removed when Markdown becomes the canonical source")
	}
	hits := ix.Search("MARKDOWN_SOURCE_MARKER", 5)
	if len(hits) == 0 || hits[0].Chunk.Format != "md" {
		t.Fatal("Markdown sibling was not indexed as the canonical source")
	}
}

func TestWatcherHandlesDelete(t *testing.T) {
	dir, file, chunks, grams, st := watchFixture(t)
	updates := make(chan *Index, 4)
	w, err := NewWatcherWith([]string{dir}, chunks, grams, st, func(ix *Index) { updates <- ix })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	select {
	case ix := <-updates:
		if ix.Len() != 0 {
			t.Fatalf("删除后索引应为空，实际 %d 块", ix.Len())
		}
	case <-time.After(8 * time.Second):
		t.Fatal("删除文件后没有收到索引更新回调")
	}
}

func TestCompactCopyKeepsPostingsConsistent(t *testing.T) {
	chunks := testChunks([]string{"一", "二", "三"}, []string{"甲", "乙", "丙"},
		[]string{"共同词 内容", "共同词 内容", "共同词 内容"})
	ix := NewIndex(chunks)
	dead := map[int32]bool{1: true}
	kept, grams := compactCopy(chunks, ix.grams, dead)
	if len(kept) != 2 {
		t.Fatalf("压缩后应有 2 块，实际 %d", len(kept))
	}
	for term, ids := range grams {
		for _, id := range ids {
			if int(id) >= len(kept) {
				t.Fatalf("词元 %q 的 postings 越界: %d", term, id)
			}
		}
	}
}
