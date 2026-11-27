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
	updates := make(chan *Index, 4)
	w, err := NewWatcherWith([]string{dir}, chunks, grams, st, func(ix *Index) { updates <- ix })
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
	case ix := <-updates:
		if len(ix.Search("独立概念", 5)) == 0 {
			t.Fatal("新增文件没有被索引")
		}
	case <-time.After(8 * time.Second):
		t.Fatal("新增文件后没有收到索引更新回调")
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
