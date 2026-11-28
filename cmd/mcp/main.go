// Command mcp 把面试文档库暴露成 MCP 工具，供练习时的 Agent 直接检索。
//
// 用 stdio 传输，一行一个 JSON-RPC 2.0 消息。stdout 只写协议数据，所有
// 诊断信息走 stderr——否则客户端会把日志当成协议内容解析失败。
//
// 不引入 mcp-go 之类的依赖：本地工具只用到 initialize / tools/list /
// tools/call 三个方法，标准库一百来行就够，也避免和 GUI 抢模块版本。
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"interviewdeck/internal/imdex"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type server struct {
	ix       atomic.Pointer[imdex.Index] // 文件监听更新时整体替换，读写无锁
	jdMu     sync.Mutex
	jdix     *imdex.Index                // 不含 JD/投递材料的证据索引，首次 jd_match 才建
	jdSource *imdex.Index                // jdix 是基于哪份索引建的
	st       atomic.Pointer[imdex.Stats] // 文件监听更新后同步替换索引统计
}

// jdIndex 按需建 JD 证据索引：重建倒排要 1.5 秒，不该拖慢每次握手启动。
// 索引被文件监听更新后 source 指针会变，下一次调用才重建。
func (s *server) jdIndex() *imdex.Index {
	s.jdMu.Lock()
	defer s.jdMu.Unlock()
	cur := s.ix.Load()
	if s.jdix == nil || s.jdSource != cur {
		s.jdix = imdex.JDIndex(cur)
		s.jdSource = cur
	}
	return s.jdix
}

func main() {
	root := flag.String("root", "D:/面试用", "文档库根目录")
	flag.Parse()

	chunks, grams, st, err := imdex.Open(*root, false)
	if err != nil {
		fmt.Fprintln(os.Stderr, "建立索引失败:", err)
		os.Exit(1)
	}
	ix := imdex.NewIndexWith(chunks, grams)
	if db, err := imdex.LoadReviews(); err == nil {
		ix.ApplyReview(db)
	}
	s := &server{}
	s.ix.Store(ix)
	s.st.Store(&st)
	fmt.Fprintf(os.Stderr, "interview-deck MCP ready: %d 篇 / %d 块（缓存=%v）\n",
		st.Indexed, st.Chunks, st.Cached)

	// 文档改动后自动替换索引；JD 索引按 source 指针判断是否过期。
	w, err := imdex.NewWatcherWithStats([]string{*root}, chunks, ix.Grams(), st, func(next *imdex.Index, nextStats imdex.Stats) {
		s.ix.Store(next)
		s.st.Store(&nextStats)
		fmt.Fprintln(os.Stderr, "interview-deck MCP: 检测到文档变化，索引已更新")
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "文件监听启动失败:", err)
	} else {
		defer w.Close()
	}
	s.serve(os.Stdin, os.Stdout)
}

func (s *server) serve(in io.Reader, out io.Writer) {
	enc := json.NewEncoder(out)
	sc := bufio.NewScanner(in)
	// JD 可能整段粘贴，默认 64KB 的扫描上限不够。
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		resp := s.handleLine([]byte(line))
		if resp == nil { // 通知类消息不回
			continue
		}
		if err := enc.Encode(resp); err != nil {
			return
		}
	}
	if err := sc.Err(); err != nil {
		fmt.Fprintln(os.Stderr, "stdin 读取失败:", err)
	}
}

func (s *server) handleLine(raw []byte) *rpcResponse {
	var req rpcRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return &rpcResponse{
			JSONRPC: "2.0", ID: json.RawMessage("null"),
			Error: &rpcError{Code: -32700, Message: "Parse error"},
		}
	}
	result, rpcErr := s.dispatch(req)
	if len(req.ID) == 0 { // 通知：有错误也只在 stderr 记一笔
		if rpcErr != nil {
			fmt.Fprintln(os.Stderr, "通知处理失败:", req.Method, rpcErr.Message)
		}
		return nil
	}
	resp := &rpcResponse{JSONRPC: "2.0", ID: req.ID}
	if rpcErr != nil {
		resp.Error = rpcErr
	} else {
		resp.Result = result
	}
	return resp
}

func (s *server) dispatch(req rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		ver := p.ProtocolVersion
		if ver == "" {
			ver = "2025-06-18"
		}
		return map[string]any{
			"protocolVersion": ver,
			"capabilities": map[string]any{
				"tools": map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{"name": "interview-deck", "version": "1.0.0"},
			"instructions": "面试文档库检索工具。先 search 找证据，再 read_section 读全文；" +
				"jd_match 能把岗位要求逐条对照笔记给出命中矩阵。",
		}, nil
	case "notifications/initialized", "notifications/cancelled":
		return nil, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": toolDefinitions()}, nil
	case "resources/list":
		return map[string]any{"resources": []any{}}, nil
	case "prompts/list":
		return map[string]any{"prompts": []any{}}, nil
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{Code: -32602, Message: "Invalid params"}
		}
		text, failed := s.callTool(p.Name, p.Arguments)
		return map[string]any{
			"content": []any{map[string]any{"type": "text", "text": text}},
			"isError": failed,
		}, nil
	default:
		return nil, &rpcError{Code: -32601, Message: "Method not found: " + req.Method}
	}
}

func toolDefinitions() []any {
	return []any{
		tool("search", "全文检索面试笔记，中文按二元组匹配，支持 \"精确短语\"、-排除、tag:/path:/fmt: 语法。返回路径、行号和正文片段。",
			map[string]any{
				"query":  prop("string", "检索词，空格为 AND"),
				"limit":  prop("integer", "返回条数，默认 5"),
				"format": prop("string", "限制格式：md / html / docx"),
				"tag":    prop("string", "限制目录标签子串"),
				"fold":   prop("integer", "每篇文档最多几条，默认 2，0 表示不折叠"),
			}, []string{"query"}),
		tool("read_section", "读取命中小节的完整正文。给 hash / path / query 三者之一即可。",
			map[string]any{
				"hash":    prop("string", "search 结果里的 hash，最精确"),
				"path":    prop("string", "文档路径片段"),
				"section": prop("string", "小节标题片段"),
				"query":   prop("string", "检索词，取第一条命中"),
			}, nil),
		tool("review_due", "列出今天到期的复习卡片，优先强化池里的错题。",
			map[string]any{"limit": prop("integer", "返回条数，默认 5")}, nil),
		tool("mark_review", "记录一次复习评定，会写回 review.json。",
			map[string]any{
				"hash":  prop("string", "卡片 hash"),
				"grade": prop("string", "again / hard / good"),
			}, []string{"hash", "grade"}),
		tool("jd_match", "把岗位描述逐条对照自己的笔记，输出硬命中/弱命中/缺口矩阵和证据。",
			map[string]any{
				"jd":    prop("string", "岗位描述全文，换行分隔各条要求"),
				"limit": prop("integer", "最多分析几条要求，默认 40"),
			}, []string{"jd"}),
		tool("stats", "查看索引规模与复习进度。", map[string]any{}, nil),
	}
}

func tool(name, desc string, props map[string]any, required []string) map[string]any {
	return map[string]any{
		"name":        name,
		"description": desc,
		"inputSchema": map[string]any{
			"type":       "object",
			"properties": props,
			"required":   required,
		},
	}
}

func prop(typ, desc string) map[string]any {
	return map[string]any{"type": typ, "description": desc}
}

func (s *server) callTool(name string, args map[string]any) (string, bool) {
	switch name {
	case "search":
		q := argString(args, "query")
		if q == "" {
			return "缺少 query", true
		}
		limit := argInt(args, "limit", 5)
		fold := argInt(args, "fold", 2)
		hits := s.ix.Load().SearchFormat(q, 0, argString(args, "format"))
		if tag := argString(args, "tag"); tag != "" {
			kept := hits[:0]
			for _, h := range hits {
				if strings.Contains(strings.Join(h.Chunk.Tags, "/"), tag) {
					kept = append(kept, h)
				}
			}
			hits = kept
		}
		hits = imdex.FoldByDoc(hits, fold)
		if limit > 0 && len(hits) > limit {
			hits = hits[:limit]
		}
		if len(hits) == 0 {
			return fmt.Sprintf("「%s」没有命中。试试更短的词，或去掉 tag / fmt 限制。", q), false
		}
		var b strings.Builder
		fmt.Fprintf(&b, "「%s」命中 %d 条：\n\n", q, len(hits))
		for i, h := range hits {
			c := h.Chunk
			fmt.Fprintf(&b, "%d. [%s] %s\n", i+1, c.Format, c.Section)
			fmt.Fprintf(&b, "   %s:%d · hash=%s · score=%.2f\n", c.Path, c.Line, c.Hash, h.Score)
			b.WriteString("   " + plainSnippet(c.Body, 220) + "\n\n")
		}
		return b.String(), false

	case "read_section":
		var picked []imdex.Chunk
		if hash := argString(args, "hash"); hash != "" {
			for _, c := range s.ix.Load().Chunks() {
				if c.Hash == hash {
					picked = append(picked, c)
					break
				}
			}
		} else if path := argString(args, "path"); path != "" {
			sec := argString(args, "section")
			for _, c := range s.ix.Load().Chunks() {
				if strings.Contains(c.Path, path) && (sec == "" || strings.Contains(c.Section, sec)) {
					picked = append(picked, c)
				}
			}
		} else if q := argString(args, "query"); q != "" {
			for _, h := range s.ix.Load().Search(q, 1) {
				picked = append(picked, h.Chunk)
			}
		} else {
			return "需要 hash / path / query 三者之一", true
		}
		if len(picked) == 0 {
			return "没有找到对应小节", true
		}
		limit := argInt(args, "limit", 1)
		if limit > 0 && len(picked) > limit {
			picked = picked[:limit]
		}
		var b strings.Builder
		for _, c := range picked {
			fmt.Fprintf(&b, "## %s\n%s:%d · hash=%s · %s\n\n%s\n\n",
				c.Section, c.Path, c.Line, c.Hash, strings.Join(c.Tags, " › "), c.Body)
		}
		return b.String(), false

	case "review_due":
		db, _ := imdex.LoadReviews()
		now := time.Now()
		limit := argInt(args, "limit", 5)
		var due []imdex.Chunk
		for _, c := range s.ix.Load().Chunks() {
			st := db.States[c.Hash]
			if st == nil || st.Due > now.Unix() {
				continue
			}
			if db.Weak[c.Hash] {
				due = append([]imdex.Chunk{c}, due...) // 强化池排前面
			} else {
				due = append(due, c)
			}
		}
		if limit > 0 && len(due) > limit {
			due = due[:limit]
		}
		if len(due) == 0 {
			return "今天没有到期的卡片。", false
		}
		var b strings.Builder
		sum := db.Summarize(now)
		fmt.Fprintf(&b, "到期 %d 张（强化池 %d 张）：\n\n", len(due), sum.Weak)
		for i, c := range due {
			fmt.Fprintf(&b, "%d. %s\n   %s · hash=%s\n   %s\n\n",
				i+1, c.Section, c.Path, c.Hash, plainSnippet(c.Body, 260))
		}
		return b.String(), false

	case "mark_review":
		hash := argString(args, "hash")
		if hash == "" {
			return "缺少 hash", true
		}
		var grade imdex.Grade
		switch strings.ToLower(argString(args, "grade")) {
		case "again", "a":
			grade = imdex.Again
		case "hard", "h":
			grade = imdex.Hard
		case "good", "g", "":
			grade = imdex.Good
		default:
			return "grade 只能是 again / hard / good", true
		}
		db, err := imdex.LoadReviews()
		if err != nil {
			return "读取复习记录失败: " + err.Error(), true
		}
		st := db.Mark(hash, grade, time.Now())
		if err := db.Save(); err != nil {
			return "保存复习记录失败: " + err.Error(), true
		}
		return fmt.Sprintf("已记录：等级 %d，下次到期 %s", st.Level,
			time.Unix(st.Due, 0).Format("2006-01-02")), false

	case "jd_match":
		jd := argString(args, "jd")
		if jd == "" {
			return "缺少 jd", true
		}
		rep := imdex.AnalyzeJD(s.jdIndex(), jd)
		if limit := argInt(args, "limit", 40); limit > 0 && len(rep.Items) > limit {
			rep.Items = rep.Items[:limit]
			rep.Hard, rep.Weak, rep.Gap = 0, 0, 0
			for _, it := range rep.Items {
				switch it.Verdict {
				case imdex.JDHard:
					rep.Hard++
				case imdex.JDWeak:
					rep.Weak++
				case imdex.JDGap:
					rep.Gap++
				}
			}
		}
		return rep.Markdown(), false

	case "stats":
		db, _ := imdex.LoadReviews()
		sum := db.Summarize(time.Now())
		st := s.st.Load()
		if st == nil {
			st = &imdex.Stats{}
		}
		return fmt.Sprintf("索引 %d 篇 / %d 块 / %d 字（缓存=%v）\n复习：跟踪 %d 张 · 到期 %d 张 · 强化池 %d 张 · 已掌握 %d 张",
			st.Indexed, st.Chunks, st.Chars, st.Cached,
			sum.Tracked, sum.Due, sum.Weak, sum.Mastered), false

	default:
		return "未知工具: " + name, true
	}
}

func argString(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func argInt(args map[string]any, key string, def int) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	case string:
		var n int
		if _, err := fmt.Sscan(v, &n); err == nil {
			return n
		}
	}
	return def
}

// plainSnippet 给 Agent 看的正文片段，不带 ANSI 颜色。
func plainSnippet(body string, width int) string {
	s := strings.Join(strings.Fields(strings.ReplaceAll(body, "\n", " ")), " ")
	r := []rune(s)
	if len(r) > width {
		return string(r[:width]) + "…"
	}
	return s
}
