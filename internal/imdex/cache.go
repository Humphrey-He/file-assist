package imdex

import (
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// cacheVersion 在切块、分词、打分或 Chunk 结构变化时递增，旧缓存随之作废。
const cacheVersion = 8

// Cache 落盘的内容：文件夹清单 + 切好的块 + 倒排表。
//
// 倒排也存：一万多块重建要 1.1 秒，读回来约 0.2 秒。代价是文件变大，
// 但换来的「按回车立刻出结果」值得。每个工作区（文件夹组合）一个文件。
type Cache struct {
	Version   int
	Key       string // 文件夹组合的指纹，区分不同工作区
	Roots     []string
	Stamp     []FileEntry
	Documents map[string]DocumentInfo
	Chunks    []Chunk
	Grams     map[string][]int32
	Stats     Stats // 上次构建的统计，命中缓存时直接复用
}

// Open 是单文件夹入口；多文件夹工作区走 OpenRoots。
func Open(root string, force bool) ([]Chunk, map[string][]int32, Stats, error) {
	return OpenRoots([]string{root}, force)
}

// OpenRoots 扫描一组文件夹，优先读这组文件夹专属的磁盘缓存。
func OpenRoots(roots []string, force bool) ([]Chunk, map[string][]int32, Stats, error) {
	if len(roots) == 0 {
		return nil, nil, Stats{}, os.ErrInvalid
	}
	opts := Options{Roots: roots, SkipDirs: DefaultSkipDirs}
	key := cacheKey(roots)

	if !force {
		if stamp, err := Collect(opts); err == nil {
			if c, e := LoadCache(key); e == nil && c.Matches(stamp) {
				st := c.Stats
				st.Cached = true
				st.Elapsed = 0
				return c.Chunks, c.Grams, st, nil
			}
		}
	}

	chunks, st, documents, err := LoadDetailed(opts)
	if err != nil {
		return nil, nil, st, err
	}
	grams := NewIndex(chunks).Grams()
	if stamp, e := Collect(opts); e == nil {
		_ = SaveCache(&Cache{Key: key, Roots: roots, Stamp: stamp, Documents: documents, Chunks: chunks, Grams: grams, Stats: st}, key)
	}
	return chunks, grams, st, nil
}

// cacheKey 用文件夹列表的指纹给缓存文件命名，避免工作区之间互相覆盖。
func cacheKey(roots []string) string {
	sum := sha256.Sum256([]byte(strings.Join(roots, "\x00")))
	return hex.EncodeToString(sum[:6])
}

// CachePath 返回默认缓存文件位置。
func CachePath() (string, error) { return CachePathFor("") }

// CachePathFor 返回某个工作区的缓存文件位置。
//
// 默认落在当前目录的 .cache/ 下，不用 os.UserConfigDir：那会写到 C 盘的
// AppData，而索引文件有几十兆，不该占系统盘。要换位置设 INTERVIEW_DECK_CACHE。
func CachePathFor(key string) (string, error) {
	dir := ".cache"
	if env := os.Getenv("INTERVIEW_DECK_CACHE"); env != "" {
		dir = env
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return "", err
	}
	name := "index.gob"
	if key != "" {
		name = "index-" + key + ".gob"
	}
	return filepath.Join(abs, name), nil
}

// LoadCache 读出缓存；版本、工作区指纹不符或不存在都当作没有。
func LoadCache(key string) (*Cache, error) {
	path, err := CachePathFor(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var c Cache
	if err := gob.NewDecoder(f).Decode(&c); err != nil {
		return nil, err
	}
	if c.Version != cacheVersion || c.Key != key || len(c.Chunks) == 0 {
		return nil, os.ErrNotExist
	}
	return &c, nil
}

// SaveCache 原子写入缓存：先写临时文件再改名，避免中断留下半个文件。
func SaveCache(c *Cache, key string) error {
	path, err := CachePathFor(key)
	if err != nil {
		return err
	}
	c.Version = cacheVersion
	c.Key = key

	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if err := gob.NewEncoder(f).Encode(c); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// Matches 判断磁盘上的文件清单是否与缓存一致。
//
// 比的是路径集合 + 每个文件的 mtime 与大小：任一篇被编辑、新增或删除，
// 都会让这里返回 false，进而全量重建。
func (c *Cache) Matches(stamp []FileEntry) bool {
	if len(stamp) != len(c.Stamp) {
		return false
	}
	a := make([]FileEntry, len(stamp))
	copy(a, stamp)
	b := make([]FileEntry, len(c.Stamp))
	copy(b, c.Stamp)

	sort.Slice(a, func(i, j int) bool { return a[i].Rel < a[j].Rel })
	sort.Slice(b, func(i, j int) bool { return b[i].Rel < b[j].Rel })

	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
