package imdex

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Options 控制扫描范围。
type Options struct {
	Roots    []string // 文档库根目录
	SkipDirs []string // 命中即整棵跳过的目录名
}

// DefaultSkipDirs 是要排除的目录：前几个是工具缓存与临时产物，
// tmp 下多为中间文件、整天在变，放进来只会让缓存永远失效。
var DefaultSkipDirs = []string{".workbuddy", "node_modules", ".git", ".zcode", "tmp", ".cache"}

// FileEntry 是一篇文档在磁盘上的状态。
//
// 只用 mtime + size 判断是否变化，不读内容：858 个文件 stat 一遍约 50ms，
// 而读一遍内容要 1.4 秒，这是缓存能省下时间的前提。
type FileEntry struct {
	Rel     string // 相对根目录的路径，/ 分隔
	ModTime int64  // Unix 纳秒
	Size    int64
}

// DocumentInfo is the canonicalized content metadata for one readable source file.
type DocumentInfo struct {
	Hash  string
	Chars int64
}

// Stats 是一次扫描的结果，用于确认索引覆盖了哪些东西。
type Stats struct {
	Files      int           // 遇到的 md / html 文件数
	Indexed    int           // 实际索引的文档数
	Duplicates int           // 因内容重复被跳过的文档数
	Skipped    int           // 因过大或读失败被跳过的文件数
	Chunks     int           // 切出的小节数
	Chars      int64         // 索引的正文字符数
	Elapsed    time.Duration // 扫描 + 切块耗时
	Cached     bool          // 本次是否直接用了磁盘缓存
	CacheAge   time.Duration // 缓存文件的年龄
}

// maxFileBytes 是单文件上限：超过 400KB 的多是从 PDF 或网页整篇转来的，
// 噪声大且会挤占结果位。
const maxFileBytes = 400 << 10

// Collect 只遍历并 stat，不读内容，用于判断缓存是否过期。
func Collect(opts Options) ([]FileEntry, error) {
	skip := make(map[string]struct{}, len(opts.SkipDirs))
	for _, d := range opts.SkipDirs {
		skip[d] = struct{}{}
	}
	var out []FileEntry
	for _, root := range opts.Roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // 单个目录没权限不该中断整次扫描
			}
			if d.IsDir() {
				if _, hit := skip[d.Name()]; hit && path != root {
					return filepath.SkipDir
				}
				return nil
			}
			ext := strings.ToLower(filepath.Ext(path))
			if ext != ".md" && ext != ".html" && ext != ".htm" && ext != ".docx" {
				return nil
			}
			if isHTML(path) && hasSiblingMarkdown(path) {
				return nil // md 是源，html 只是它的排版版，避免结果重复
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				rel = path
			}
			out = append(out, FileEntry{
				Rel:     filepath.ToSlash(rel),
				ModTime: info.ModTime().UnixNano(),
				Size:    info.Size(),
			})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Load 扫描目录、切块、按整篇内容去重。
//
// 去重的必要性：库里有 AI网关 与 AI网关_迁移前备份 这种整份备份，
// 不去重会让同一段知识在结果里出现两遍，把真正要的挤下去。
func Load(opts Options) ([]Chunk, Stats, error) {
	chunks, st, _, err := LoadDetailed(opts)
	return chunks, st, err
}

// LoadDetailed is Load with the canonical content hash of every readable document.
// The watcher keeps these hashes even for duplicate documents that produced no chunks,
// so changing or removing the canonical copy can restore the same document as Load.
func LoadDetailed(opts Options) ([]Chunk, Stats, map[string]DocumentInfo, error) {
	start := time.Now()
	var (
		chunks []Chunk
		st     Stats
	)
	documents := make(map[string]DocumentInfo)
	skip := make(map[string]struct{}, len(opts.SkipDirs))
	for _, d := range opts.SkipDirs {
		skip[d] = struct{}{}
	}
	seen := make(map[string]struct{}, 1024)

	for _, root := range opts.Roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if _, hit := skip[d.Name()]; hit && path != root {
					return filepath.SkipDir
				}
				return nil
			}
			ext := strings.ToLower(filepath.Ext(path))
			if ext != ".md" && ext != ".html" && ext != ".htm" && ext != ".docx" {
				return nil
			}
			if isHTML(path) && hasSiblingMarkdown(path) {
				return nil
			}
			st.Files++

			info, err := d.Info()
			if err != nil || info.Size() > maxFileBytes {
				st.Skipped++
				return nil
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				st.Skipped++
				return nil
			}
			src := string(raw)
			switch {
			case isHTML(path):
				src = HTMLToMarkdown(src)
			case ext == ".docx":
				converted, err := docxToMarkdown(raw)
				if err != nil {
					st.Skipped++
					return nil
				}
				src = converted
			}
			if strings.TrimSpace(src) == "" {
				st.Skipped++
				return nil
			}

			rel, err := filepath.Rel(root, path)
			if err != nil {
				rel = path
			}

			docHash := hashOf(src)
			documents[documentKey(root, filepath.ToSlash(rel))] = DocumentInfo{Hash: docHash, Chars: int64(len([]rune(src)))}
			if _, dup := seen[docHash]; dup {
				st.Duplicates++
				return nil
			}
			seen[docHash] = struct{}{}

			parts := Split(rel, src)
			if len(parts) == 0 {
				return nil
			}
			if isHTML(path) {
				for i := range parts {
					parts[i].Line = htmlSourceLine(string(raw), parts[i].Section)
				}
			} else if ext == ".docx" {
				for i := range parts {
					parts[i].Line = 0 // docx 没有稳定行号
				}
			}
			for i := range parts {
				parts[i].Root = root
				parts[i].DocHash = docHash
			}
			chunks = append(chunks, parts...)
			st.Indexed++
			st.Chars += int64(len([]rune(src)))
			return nil
		})
		if err != nil {
			return nil, st, nil, err
		}
	}

	st.Chunks = len(chunks)
	st.Elapsed = time.Since(start)
	return chunks, st, documents, nil
}

func documentKey(root, rel string) string {
	return filepath.ToSlash(root) + "\x00" + filepath.ToSlash(rel)
}

// ReadAsMarkdown 把任意受支持的文档读成可渲染的 markdown 文本。
// 查看器的「全文」模式用它，避免 html 显示源码标签、docx 显示二进制乱码。
func ReadAsMarkdown(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	switch FormatOf(path) {
	case "html":
		return HTMLToMarkdown(string(raw)), nil
	case "docx":
		return docxToMarkdown(raw)
	default:
		return string(raw), nil
	}
}

// isHTML 判断文件是否是 html 版本。
func isHTML(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".html" || ext == ".htm"
}

// hasSiblingMarkdown 判断同一篇文档是否也有 markdown 源文件。
// 有的话索引 md 就够了，HTML 按钮会从 md 找到它。
func hasSiblingMarkdown(path string) bool {
	md := strings.TrimSuffix(path, filepath.Ext(path)) + ".md"
	st, err := os.Stat(md)
	return err == nil && !st.IsDir()
}
