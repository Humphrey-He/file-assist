package imdex

import "strings"

// Query 是一条解析后的检索式。
//
// 语法刻意做得小：引号取精确短语，减号排除，tag:/path:/fmt: 指定字段，
// 其余词按空格分开做 AND。这样既能覆盖 Everything 式的常用操作，
// 又不需要引入完整的查询解析器。
type Query struct {
	Terms   []string // 普通词元，按二元组打分
	Phrases []string // 必须原样出现的短语
	Exclude []string // 必须不出现的词或短语
	Tags    []string // 目录标签，子串匹配
	Paths   []string // 路径片段，子串匹配
	Formats []string // md / html / docx
}

// ParseQuery 解析检索式。引号内的空格不会拆词，也支持 tag:"26面试" 这种写法。
func ParseQuery(s string) Query {
	var q Query
	for _, tok := range lexQuery(s) {
		if tok == "" {
			continue
		}
		lower := strings.ToLower(tok)
		switch {
		case strings.HasPrefix(lower, "tag:"):
			if v := strings.TrimSpace(tok[4:]); v != "" {
				q.Tags = append(q.Tags, v)
			}
		case strings.HasPrefix(lower, "path:"):
			if v := strings.TrimSpace(tok[5:]); v != "" {
				q.Paths = append(q.Paths, v)
			}
		case strings.HasPrefix(lower, "fmt:"):
			if v := strings.ToLower(strings.TrimSpace(tok[4:])); v != "" {
				q.Formats = append(q.Formats, v)
			}
		case strings.HasPrefix(tok, "-"):
			if v := strings.TrimSpace(tok[1:]); v != "" {
				q.Exclude = append(q.Exclude, v)
			}
		case strings.HasPrefix(tok, "\"") && strings.HasSuffix(tok, "\""):
			if v := strings.TrimSpace(tok[1 : len(tok)-1]); v != "" {
				q.Phrases = append(q.Phrases, v)
			}
		default:
			q.Terms = append(q.Terms, tok)
		}
	}
	return q
}

// Match 判断一个切块是否满足短语、排除和字段限制。
// 词元覆盖率不在这里判断：那是打分器的事，这里只做硬性过滤。
func (q Query) Match(c Chunk) bool {
	text := strings.ToLower(c.DocTitle + "\n" + c.Section + "\n" + c.Body)
	for _, p := range q.Phrases {
		if !strings.Contains(text, strings.ToLower(p)) {
			return false
		}
	}
	for _, x := range q.Exclude {
		if strings.Contains(text, strings.ToLower(x)) {
			return false
		}
	}
	tags := strings.ToLower(strings.Join(c.Tags, "/"))
	for _, t := range q.Tags {
		if !strings.Contains(tags, strings.ToLower(t)) {
			return false
		}
	}
	path := strings.ToLower(c.Path)
	for _, p := range q.Paths {
		if !strings.Contains(path, strings.ToLower(p)) {
			return false
		}
	}
	for _, f := range q.Formats {
		if c.Format != f {
			return false
		}
	}
	return true
}

// lexQuery 按空格切词，但保留引号里的空格；引号本身不删，
// 交给 ParseQuery 判断是短语还是字段值。
func lexQuery(s string) []string {
	var (
		out   []string
		buf   strings.Builder
		quote bool
	)
	for _, r := range s {
		switch {
		case r == '"':
			quote = !quote
			buf.WriteRune(r)
		case (r == ' ' || r == '\t' || r == '\n') && !quote:
			if buf.Len() > 0 {
				out = append(out, buf.String())
				buf.Reset()
			}
		default:
			buf.WriteRune(r)
		}
	}
	if buf.Len() > 0 {
		out = append(out, buf.String())
	}
	return out
}
