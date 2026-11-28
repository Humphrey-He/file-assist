package main

import (
	"encoding/json"
	"strings"
	"testing"

	"interviewdeck/internal/imdex"
)

func testServer() *server {
	chunks := []imdex.Chunk{
		{Path: "notes/redis.md", Format: "md", Hash: "h1", Section: "Redis 持久化", Body: "RDB 快照与 AOF 日志是 Redis 的两种持久化方式。", Tags: []string{"notes"}, Line: 3},
		{Path: "notes/go.md", Format: "md", Hash: "h2", Section: "GMP 调度器", Body: "Go 的 GMP 模型由 goroutine、processor、machine 组成。", Tags: []string{"notes"}, Line: 7},
	}
	ix := imdex.NewIndex(chunks)
	s := &server{}
	s.ix.Store(ix)
	return s
}

func call(t *testing.T, s *server, line string) map[string]any {
	t.Helper()
	resp := s.handleLine([]byte(line))
	if resp == nil {
		t.Fatal("unexpected notification")
	}
	if resp.Error != nil {
		t.Fatalf("rpc error %d: %s", resp.Error.Code, resp.Error.Message)
	}
	m, ok := resp.Result.(map[string]any)
	if !ok {
		t.Fatalf("result type = %T", resp.Result)
	}
	return m
}

func TestInitialize(t *testing.T) {
	res := call(t, testServer(), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	if res["protocolVersion"] != "2025-03-26" {
		t.Errorf("protocol = %v", res["protocolVersion"])
	}
	caps, ok := res["capabilities"].(map[string]any)
	if !ok || caps["tools"] == nil {
		t.Errorf("missing tools capability: %v", res["capabilities"])
	}
}

func TestToolsList(t *testing.T) {
	res := call(t, testServer(), `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`)
	tools, ok := res["tools"].([]any)
	if !ok {
		t.Fatalf("tools = %T", res["tools"])
	}
	want := map[string]bool{"search": false, "read_section": false, "jd_match": false, "stats": false}
	for _, raw := range tools {
		tool := raw.(map[string]any)
		if name, ok := tool["name"].(string); ok {
			if _, ok := want[name]; ok {
				want[name] = true
			}
		}
		if tool["inputSchema"] == nil {
			t.Errorf("tool %v has no inputSchema", tool["name"])
		}
	}
	for name, found := range want {
		if !found {
			t.Errorf("tool %s not listed", name)
		}
	}
}

func TestToolCallSearch(t *testing.T) {
	res := call(t, testServer(), `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"search","arguments":{"query":"Redis","limit":2}}}`)
	if res["isError"] == true {
		t.Fatalf("search failed: %v", res["content"])
	}
	text := firstText(t, res)
	for _, want := range []string{"Redis 持久化", "notes/redis.md", "hash=h1"} {
		if !strings.Contains(text, want) {
			t.Errorf("search result missing %q:\n%s", want, text)
		}
	}
}

func TestToolCallJDMatch(t *testing.T) {
	res := call(t, testServer(), `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"jd_match","arguments":{"jd":"熟悉 Redis 持久化"}}}`)
	text := firstText(t, res)
	if !strings.Contains(text, "硬命中") {
		t.Errorf("JD report missing verdict:\n%s", text)
	}
}

func TestStatsReadsLatestWatcherSnapshot(t *testing.T) {
	s := testServer()
	updated := imdex.Stats{Indexed: 9, Chunks: 41, Chars: 1234, Cached: true}
	s.st.Store(&updated)
	res := call(t, s, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"stats","arguments":{}}}`)
	text := firstText(t, res)
	for _, want := range []string{"9 篇", "41 块", "1234 字", "缓存=true"} {
		if !strings.Contains(text, want) {
			t.Errorf("stats result missing %q:\n%s", want, text)
		}
	}
}

func TestNotificationAndParseError(t *testing.T) {
	s := testServer()
	if resp := s.handleLine([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)); resp != nil {
		t.Errorf("notification should have no response: %+v", resp)
	}
	resp := s.handleLine([]byte(`{broken`))
	if resp == nil || resp.Error == nil || resp.Error.Code != -32700 {
		t.Errorf("parse error not reported: %+v", resp)
	}
}

func firstText(t *testing.T, res map[string]any) string {
	t.Helper()
	content, ok := res["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("content = %T %v", res["content"], res["content"])
	}
	part := content[0].(map[string]any)
	text, _ := part["text"].(string)
	// 顺手确认它确实是合法 JSON 可序列化的值
	if _, err := json.Marshal(res); err != nil {
		t.Fatalf("result not serializable: %v", err)
	}
	return text
}
