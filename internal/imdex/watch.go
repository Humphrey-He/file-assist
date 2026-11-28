package imdex

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

const (
	watchDebounce      = 250 * time.Millisecond
	watchCompactAt     = 400 // 失效块攒到这个数就压缩一次内存
	maxIncrementalDocs = 32  // 一次变更文档太多时直接全量重建
)

// Watcher 监听工作区文件夹，把文档变更增量合并进索引并写回缓存。
//
// 倒排的 postings 是数组下标，删除块会让所有下标失效。这里的做法是
// 把旧块标记 dead、新块追加到末尾；落盘前统一 compact 成干净的下标。
// 这样单篇改动只需重切那一篇，不必重读整个库。
type Watcher struct {
	opts Options
	key  string

	mu        sync.RWMutex
	chunks    []Chunk
	grams     map[string][]int32
	dead      map[int32]bool
	stamp     map[int]map[string]FileEntry
	documents map[string]DocumentInfo
	st        Stats
	ix        *Index

	fsw           *fsnotify.Watcher
	onChange      func(*Index)
	onChangeStats func(*Index, Stats)
	done          chan struct{}
	closeOnce     sync.Once
}

// NewWatcher 自己加载索引并开始监听。
func NewWatcher(roots []string, onChange func(*Index)) (*Watcher, error) {
	chunks, grams, st, err := OpenRoots(roots, false)
	if err != nil {
		return nil, err
	}
	return NewWatcherWith(roots, chunks, grams, st, onChange)
}

// NewWatcherWith 复用已经加载好的索引，避免启动时读两遍缓存。
func NewWatcherWith(roots []string, chunks []Chunk, grams map[string][]int32, st Stats, onChange func(*Index)) (*Watcher, error) {
	return newWatcherWith(roots, chunks, grams, st, onChange, nil)
}

// NewWatcherWithStats is NewWatcherWith with the updated scan statistics included
// in every change callback.
func NewWatcherWithStats(roots []string, chunks []Chunk, grams map[string][]int32, st Stats, onChange func(*Index, Stats)) (*Watcher, error) {
	return newWatcherWith(roots, chunks, grams, st, nil, onChange)
}

func newWatcherWith(roots []string, chunks []Chunk, grams map[string][]int32, st Stats, onChange func(*Index), onChangeStats func(*Index, Stats)) (*Watcher, error) {
	if len(roots) == 0 {
		return nil, os.ErrInvalid
	}
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	w := &Watcher{
		opts:          Options{Roots: roots, SkipDirs: DefaultSkipDirs},
		key:           cacheKey(roots),
		chunks:        chunks,
		grams:         grams,
		dead:          make(map[int32]bool),
		stamp:         map[int]map[string]FileEntry{},
		documents:     map[string]DocumentInfo{},
		st:            st,
		fsw:           fsw,
		onChange:      onChange,
		onChangeStats: onChangeStats,
		done:          make(chan struct{}),
	}
	w.stamp = w.collectPerRoot()
	if c, err := LoadCache(w.key); err == nil && c.Documents != nil {
		w.documents = c.Documents
	} else {
		_, _, documents, loadErr := LoadDetailed(w.opts)
		if loadErr == nil {
			w.documents = documents
		}
	}
	w.rebuildIndex()
	w.addDirs()
	go w.loop()
	return w, nil
}

// Index 返回当前索引的快照指针。
func (w *Watcher) Index() *Index {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.ix
}

// Close 停止监听。
func (w *Watcher) Close() error {
	w.closeOnce.Do(func() { close(w.done) })
	return nil
}

func (w *Watcher) loop() {
	var (
		timer  *time.Timer
		timerC <-chan time.Time
	)
	defer func() {
		if timer != nil {
			timer.Stop()
		}
		_ = w.fsw.Close()
	}()
	for {
		select {
		case <-w.done:
			return
		case ev, ok := <-w.fsw.Events:
			if !ok {
				return
			}
			if w.ignored(ev.Name) {
				continue
			}
			if timer != nil {
				timer.Stop()
			}
			timer = time.NewTimer(watchDebounce)
			timerC = timer.C
		case <-timerC:
			timerC = nil
			w.refresh()
		case err, ok := <-w.fsw.Errors:
			if !ok {
				return
			}
			fmt.Fprintln(os.Stderr, "文件监听:", err)
		}
	}
}

// ignored 过滤缓存目录和不支持的文件类型。目录事件的扩展名为空，放行。
func (w *Watcher) ignored(path string) bool {
	slash := filepath.ToSlash(path)
	for _, part := range strings.Split(slash, "/") {
		for _, d := range w.opts.SkipDirs {
			if part == d {
				return true
			}
		}
	}
	ext := strings.ToLower(filepath.Ext(slash))
	return ext != "" && ext != ".md" && ext != ".html" && ext != ".htm" && ext != ".docx"
}

// collectPerRoot 按根目录下标收集文件状态，这样变更时能定位到具体根目录。
func (w *Watcher) collectPerRoot() map[int]map[string]FileEntry {
	out := make(map[int]map[string]FileEntry, len(w.opts.Roots))
	for i, root := range w.opts.Roots {
		list, err := Collect(Options{Roots: []string{root}, SkipDirs: w.opts.SkipDirs})
		if err != nil {
			continue
		}
		m := make(map[string]FileEntry, len(list))
		for _, e := range list {
			m[e.Rel] = e
		}
		out[i] = m
	}
	return out
}

type fileChange struct {
	root int
	rel  string
}

func diffStamps(oldStamp, newStamp map[int]map[string]FileEntry) (changed, removed []fileChange) {
	for i, entries := range oldStamp {
		for rel := range entries {
			if _, ok := newStamp[i][rel]; !ok {
				removed = append(removed, fileChange{root: i, rel: rel})
			}
		}
	}
	for i, entries := range newStamp {
		for rel, after := range entries {
			before, ok := oldStamp[i][rel]
			if !ok || before != after {
				changed = append(changed, fileChange{root: i, rel: rel})
			}
		}
	}
	return changed, removed
}

func (w *Watcher) refresh() {
	newStamp := w.collectPerRoot()
	w.mu.Lock()
	changed, removed := diffStamps(w.stamp, newStamp)
	if len(changed) == 0 && len(removed) == 0 {
		w.mu.Unlock()
		return
	}
	// 删除会让「因重复被跳过的文档」有机会恢复，这种全局效应只能全量重算。
	if len(removed) > 0 || len(changed) > maxIncrementalDocs {
		w.mu.Unlock()
		w.fullRebuild()
		return
	}
	sort.Slice(changed, func(i, j int) bool {
		if changed[i].root != changed[j].root {
			return changed[i].root < changed[j].root
		}
		return changed[i].rel < changed[j].rel
	})

	// If an indexed canonical file has duplicate copies, a full rebuild is needed
	// when it changes: one of the previously omitted copies may become canonical.
	counts := make(map[string]int)
	for _, doc := range w.documents {
		counts[doc.Hash]++
	}
	indexedPaths := make(map[string]bool, w.total())
	for i, c := range w.chunks {
		if !w.dead[int32(i)] {
			indexedPaths[documentKey(c.Root, c.Path)] = true
		}
	}
	for _, ch := range changed {
		key := documentKey(w.opts.Roots[ch.root], ch.rel)
		if info, ok := w.documents[key]; ok && counts[info.Hash] > 1 && indexedPaths[key] {
			w.mu.Unlock()
			w.fullRebuild()
			return
		}
	}

	// Remove stale metadata and chunks first, including duplicate sources that have
	// no Chunk representation. This keeps edits that preserve their content visible.
	for _, ch := range changed {
		delete(w.documents, documentKey(w.opts.Roots[ch.root], ch.rel))
		w.markDead(ch.root, ch.rel)
	}

	live := make(map[string]bool, w.total())
	canonical := make(map[string]string, len(w.documents))
	for _, doc := range w.documents {
		live[doc.Hash] = true
	}
	for key, doc := range w.documents {
		if prior, ok := canonical[doc.Hash]; !ok || w.documentKeyBefore(key, prior) {
			canonical[doc.Hash] = key
		}
	}
	for _, ch := range changed {
		if w.reindexFile(ch.root, ch.rel, live, canonical) {
			w.mu.Unlock()
			w.fullRebuild()
			return
		}
	}
	w.stamp = newStamp
	w.refreshStats(newStamp)
	w.st.Cached = true
	if len(w.dead) > watchCompactAt {
		w.compactLocked()
	}
	w.saveLocked(newStamp)
	w.rebuildIndex()
	ix := w.ix
	st := w.st
	w.addDirsLocked()
	w.mu.Unlock()
	if w.onChange != nil {
		w.onChange(ix)
	}
	if w.onChangeStats != nil {
		w.onChangeStats(ix, st)
	}
}

func (w *Watcher) refreshStats(stamp map[int]map[string]FileEntry) {
	indexed := make(map[string]bool)
	for i, c := range w.chunks {
		if !w.dead[int32(i)] && c.DocHash != "" {
			indexed[c.DocHash] = true
		}
	}
	w.st.Files = 0
	for _, files := range stamp {
		w.st.Files += len(files)
	}
	w.st.Indexed = len(indexed)
	w.st.Chunks = w.total()
	unique := make(map[string]bool)
	for _, doc := range w.documents {
		unique[doc.Hash] = true
	}
	w.st.Duplicates = len(w.documents) - len(unique)
	w.st.Skipped = w.st.Files - len(w.documents)
	if w.st.Skipped < 0 {
		w.st.Skipped = 0
	}
	w.st.Chars = 0
	for _, doc := range w.documents {
		if indexed[doc.Hash] {
			w.st.Chars += doc.Chars
			delete(indexed, doc.Hash)
		}
	}
}

func (w *Watcher) documentKeyBefore(a, b string) bool {
	rootA, relA, _ := strings.Cut(a, "\x00")
	rootB, relB, _ := strings.Cut(b, "\x00")
	index := func(root string) int {
		for i, candidate := range w.opts.Roots {
			if filepath.ToSlash(candidate) == root {
				return i
			}
		}
		return len(w.opts.Roots)
	}
	indexA, indexB := index(rootA), index(rootB)
	if indexA != indexB {
		return indexA < indexB
	}
	return relA < relB
}

// total 返回未失效的块数，调用方持 w.mu。
func (w *Watcher) total() int { return len(w.chunks) - len(w.dead) }

// markDead 把某个文档旧有的块标记为失效。
func (w *Watcher) markDead(rootIdx int, rel string) {
	root := filepath.ToSlash(w.opts.Roots[rootIdx])
	for i := range w.chunks {
		if w.dead[int32(i)] {
			continue
		}
		c := &w.chunks[i]
		if filepath.ToSlash(c.Root) == root && c.Path == rel {
			w.dead[int32(i)] = true
		}
	}
}

// reindexFile 只重切一篇文档，把新块追加到末尾并更新倒排。
func (w *Watcher) reindexFile(rootIdx int, rel string, live map[string]bool, canonical map[string]string) bool {
	root := w.opts.Roots[rootIdx]
	abs := filepath.Join(root, filepath.FromSlash(rel))
	ext := strings.ToLower(filepath.Ext(abs))
	if ext != ".md" && ext != ".html" && ext != ".htm" && ext != ".docx" {
		return false
	}
	if isHTML(abs) && hasSiblingMarkdown(abs) {
		return false // md 是源，html 不单独入索引
	}
	info, err := os.Stat(abs)
	if err != nil || info.IsDir() || info.Size() > maxFileBytes {
		return false
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return false
	}
	src := string(raw)
	switch {
	case isHTML(abs):
		src = HTMLToMarkdown(src)
	case ext == ".docx":
		converted, err := docxToMarkdown(raw)
		if err != nil {
			return false
		}
		src = converted
	}
	if strings.TrimSpace(src) == "" {
		return false
	}
	docHash := hashOf(src)
	key := documentKey(root, rel)
	w.documents[key] = DocumentInfo{Hash: docHash, Chars: int64(len([]rune(src)))}
	if live[docHash] {
		if first, ok := canonical[docHash]; ok && w.documentKeyBefore(key, first) {
			return true // 新的全量扫描首选文档更靠前，需要重建以换 canonical source。
		}
		return false // 和全量 Load 一样，整篇内容重复时只保留首篇
	}
	parts := Split(rel, src)
	if isHTML(abs) {
		for i := range parts {
			parts[i].Line = htmlSourceLine(string(raw), parts[i].Section)
		}
	} else if ext == ".docx" {
		for i := range parts {
			parts[i].Line = 0
		}
	}
	for i := range parts {
		parts[i].Root = root
		parts[i].Format = FormatOf(rel)
		parts[i].DocHash = docHash
		id := int32(len(w.chunks))
		w.chunks = append(w.chunks, parts[i])
		for _, t := range dedup(tokenize(parts[i].DocTitle + " " + parts[i].Section + " " + parts[i].Body)) {
			w.grams[t] = append(w.grams[t], id)
		}
	}
	live[docHash] = true
	canonical[docHash] = key
	return false
}

// fullRebuild 用于删除或大规模变更，仍是一次全量扫描。
func (w *Watcher) fullRebuild() {
	chunks, st, documents, err := LoadDetailed(w.opts)
	if err != nil {
		return
	}
	grams := NewIndex(chunks).Grams()
	w.mu.Lock()
	w.chunks, w.grams, w.st, w.documents = chunks, grams, st, documents
	w.dead = make(map[int32]bool)
	w.stamp = w.collectPerRoot()
	w.rebuildIndex()
	w.saveLocked(w.stamp)
	w.addDirsLocked()
	ix := w.ix
	st = w.st
	w.mu.Unlock()
	if w.onChange != nil {
		w.onChange(ix)
	}
	if w.onChangeStats != nil {
		w.onChangeStats(ix, st)
	}
}

// compactLocked 把失效块清掉并重编号 postings。调用方持 w.mu。
func (w *Watcher) compactLocked() {
	remap := make(map[int32]int32, len(w.chunks))
	kept := make([]Chunk, 0, w.total())
	for i := range w.chunks {
		if w.dead[int32(i)] {
			continue
		}
		remap[int32(i)] = int32(len(kept))
		kept = append(kept, w.chunks[i])
	}
	grams := make(map[string][]int32, len(w.grams))
	for term, ids := range w.grams {
		var live []int32
		for _, id := range ids {
			if newID, ok := remap[id]; ok {
				live = append(live, newID)
			}
		}
		if len(live) > 0 {
			grams[term] = live
		}
	}
	w.chunks, w.grams = kept, grams
	w.dead = make(map[int32]bool)
}

// saveLocked 写缓存前先压缩出干净下标，保证下次启动直接命中。
func (w *Watcher) saveLocked(stamp map[int]map[string]FileEntry) {
	flat := make([]FileEntry, 0, len(stamp))
	for _, entries := range stamp {
		for _, e := range entries {
			flat = append(flat, e)
		}
	}
	chunks, grams := compactCopy(w.chunks, w.grams, w.dead)
	st := w.st
	st.Chunks = len(chunks)
	st.Cached = true
	_ = SaveCache(&Cache{
		Key: w.key, Roots: w.opts.Roots, Stamp: flat,
		Documents: w.documents, Chunks: chunks, Grams: grams, Stats: st,
	}, w.key)
}

// compactCopy 与 compactLocked 同样逻辑，但不修改原切片，用于落盘。
func compactCopy(chunks []Chunk, grams map[string][]int32, dead map[int32]bool) ([]Chunk, map[string][]int32) {
	if len(dead) == 0 {
		return chunks, grams
	}
	remap := make(map[int32]int32, len(chunks))
	kept := make([]Chunk, 0, len(chunks)-len(dead))
	for i := range chunks {
		if dead[int32(i)] {
			continue
		}
		remap[int32(i)] = int32(len(kept))
		kept = append(kept, chunks[i])
	}
	out := make(map[string][]int32, len(grams))
	for term, ids := range grams {
		var live []int32
		for _, id := range ids {
			if newID, ok := remap[id]; ok {
				live = append(live, newID)
			}
		}
		if len(live) > 0 {
			out[term] = live
		}
	}
	return kept, out
}

// rebuildIndex 生成对外的 Index 快照。调用方持 w.mu。
func (w *Watcher) rebuildIndex() {
	next := NewIndexWithDead(w.chunks, w.grams, w.dead)
	if db, err := LoadReviews(); err == nil {
		next.ApplyReview(db)
	}
	w.ix = next
}

// addDirs 把工作区下所有目录加进监听；新建子目录时也要能继续监听。
func (w *Watcher) addDirs() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.addDirsLocked()
}

func (w *Watcher) addDirsLocked() {
	skip := make(map[string]bool, len(w.opts.SkipDirs))
	for _, d := range w.opts.SkipDirs {
		skip[d] = true
	}
	for _, root := range w.opts.Roots {
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return nil
			}
			if skip[d.Name()] && path != root {
				return filepath.SkipDir
			}
			_ = w.fsw.Add(path) // 重复 Add 返回 EEXIST，忽略即可
			return nil
		})
	}
}
