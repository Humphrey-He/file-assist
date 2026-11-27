// Package imdex 把面试文档切成可检索的小节。
//
// 文档不是 Q&A 结构，而是按 ##/### 分节的课程笔记，所以切块靠标题层级，
// 不靠解析问答。每块保留文档标题和路径标签，检索结果才有上下文。
package imdex

import (
	"path/filepath"
	"strings"
	"unicode"
)

// 小块并入上一块，避免出现"见上图"这种没法用的碎片。
const minSectionRunes = 80

// 过大的小节按段落再切，避免单块塞满整篇挤掉其他结果。
const maxSectionRunes = 2400

// Chunk 是一张可以检索、可以当复习卡片的切片。
type Chunk struct {
	Root     string   // 源文件所属的文件夹根（绝对路径），多工作区时用于打开原文
	Path     string   // 相对文档库根目录的路径，用 / 分隔
	Format   string   // 文档格式：md / html / docx
	DocTitle string   // 文档的一级标题，缺省用文件名
	Section  string   // 小节标题，含父级小节，用 " / " 连接
	Body     string   // 小节正文
	Tags     []string // 从目录层级推出的标签
	Hash     string   // 内容指纹，用于去重
	Line     int      // 正文在源文件里的起始行号（1 起），方便跳转编辑器
}

// FormatOf 从文件扩展名推出格式标签，供界面和 CLI 按格式筛选。
func FormatOf(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".html", ".htm":
		return "html"
	case ".docx":
		return "docx"
	case ".doc":
		return "doc"
	default:
		return "md"
	}
}

// Tags 从路径推断标签：每一级目录都是一个标签。
//
//	26面试/03_专题补强/AI网关/01_协议规范/x.md
//	→ [26面试 03_专题补强 AI网关 01_协议规范]
func Tags(path string) []string {
	parts := strings.Split(filepath.ToSlash(path), "/")
	if len(parts) <= 1 {
		return nil
	}
	out := make([]string, 0, len(parts)-1)
	for _, p := range parts[:len(parts)-1] {
		if p == "" || p == "." {
			continue
		}
		out = append(out, p)
	}
	return out
}

// Split 把一篇 markdown 切成小节。
//
// 切分点是 ## 和 ###；# 视为文档标题，只记一次。代码围栏里的 # 不算标题，
// 否则 shell 注释会把文档切碎。
func Split(path, source string) []Chunk {
	src := strings.ReplaceAll(source, "\r\n", "\n")
	lines := strings.Split(src, "\n")

	var (
		docTitle  = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		h2, h3    string
		buf       []string
		out       []Chunk
		inFence   bool
		fenceMark string
		lineNo    int // 当前读到的行号，1 起
		bodyStart = 1 // 当前块正文的起始行号
	)

	flush := func() {
		body := strings.TrimSpace(strings.Join(buf, "\n"))
		buf = buf[:0]
		if body == "" {
			return
		}
		out = append(out, buildChunk(path, docTitle, joinSection(h2, h3), body, bodyStart))
	}

	for _, line := range lines {
		lineNo++
		trimmed := strings.TrimSpace(line)

		// 代码围栏的开合，只在行首 ``` 或 ~~~ 时切换
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			mark := trimmed[:3]
			switch {
			case !inFence:
				inFence, fenceMark = true, mark
			case mark == fenceMark:
				inFence = false
			}
			buf = append(buf, line)
			continue
		}
		if inFence {
			buf = append(buf, line)
			continue
		}

		switch {
		case strings.HasPrefix(trimmed, "### "):
			flush()
			h3 = strings.TrimSpace(trimmed[4:])
			bodyStart = lineNo + 1
		case strings.HasPrefix(trimmed, "## "):
			flush()
			h2 = strings.TrimSpace(trimmed[3:])
			h3 = ""
			bodyStart = lineNo + 1
		case strings.HasPrefix(trimmed, "# "):
			flush()
			docTitle = strings.TrimSpace(trimmed[2:])
			h2, h3 = "", ""
			bodyStart = lineNo + 1
		default:
			buf = append(buf, line)
		}
	}
	flush()

	return mergeSmall(out)
}

func joinSection(h2, h3 string) string {
	switch {
	case h2 != "" && h3 != "":
		return h2 + " / " + h3
	case h2 != "":
		return h2
	default:
		return h3
	}
}

func runeLen(s string) int {
	n := 0
	for range s {
		n++
	}
	return n
}

// buildChunk 组装单块；过长的正文按空行切段，拼到接近上限为止。
func buildChunk(path, docTitle, section, body string, line int) Chunk {
	c := Chunk{
		Path:     filepath.ToSlash(path),
		Format:   FormatOf(path),
		DocTitle: docTitle,
		Section:  section,
		Body:     body,
		Tags:     Tags(path),
		Line:     line,
	}
	if runeLen(body) > maxSectionRunes {
		c.Body = truncateAtParagraph(body, maxSectionRunes)
	}
	c.Hash = hashOf(c.DocTitle + "\x00" + c.Section + "\x00" + body)
	return c
}

// truncateAtParagraph 在不超过 limit 的前提下，尽量在空行处截断。
func truncateAtParagraph(body string, limit int) string {
	paras := strings.Split(body, "\n\n")
	var b strings.Builder
	used := 0
	for _, p := range paras {
		n := runeLen(p)
		if used > 0 && used+n > limit {
			break
		}
		if used > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(p)
		used += n
	}
	if b.Len() == 0 {
		// 单段就超限，硬切
		r := []rune(body)
		if len(r) > limit {
			r = r[:limit]
		}
		return string(r)
	}
	return b.String()
}

// mergeSmall 把过短的小节并进前一块，标题取前一块的。
func mergeSmall(in []Chunk) []Chunk {
	if len(in) == 0 {
		return in
	}
	out := make([]Chunk, 0, len(in))
	for _, c := range in {
		if len(out) > 0 && runeLen(c.Body) < minSectionRunes {
			prev := &out[len(out)-1]
			prev.Body += "\n\n" + c.Body
			prev.Hash = hashOf(prev.DocTitle + "\x00" + prev.Section + "\x00" + prev.Body)
			continue
		}
		out = append(out, c)
	}
	return out
}

// isWordRune 决定哪些字符参与二元组索引：汉字、字母、数字。
// 标点和空白天然是词边界，切进去只会放大噪声。
func isWordRune(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.IsLetter(r) || unicode.IsDigit(r)
}
