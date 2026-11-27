package imdex

import "sort"

// synonymTable 是面试语料的领域同义词：中文标题配英文正文是常见写法，
// 只搜一边会漏。这里只放高频概念，且都写全双向，避免查询时再反查。
//
// 这是查询侧扩展，不写进倒排：索引格式不变、缓存版本不变，老缓存照用。
var synonymTable = map[string][]string{
	"事务":   {"transaction", "tx"},
	"分布式":  {"distributed"},
	"缓存":   {"cache", "caching"},
	"索引":   {"index"},
	"并发":   {"concurrency", "concurrent"},
	"协程":   {"goroutine"},
	"垃圾回收": {"gc"},
	"消息队列": {"mq", "kafka"},
	"负载均衡": {"loadbalance", "lb"},
	"熔断":   {"circuitbreaker"},
	"限流":   {"ratelimit"},
	"幂等":   {"idempotent"},
	"容器":   {"container", "docker"},
	"微服务":  {"microservice"},
	"网关":   {"gateway"},
	"链路追踪": {"tracing", "trace"},
	"一致性":  {"consistency"},
	"高可用":  {"ha"},
}

func init() {
	// 反向也补上：搜 transaction 时能扩回「事务」，搜 tx 也能扩回。
	for key, vals := range synonymTable {
		for _, v := range vals {
			if _, exists := synonymTable[v]; exists {
				continue
			}
			synonymTable[v] = append(synonymTable[v], key)
		}
	}
}

// expansion 是一条查询扩展词。weight 低于 1 表示它是兜底召回，
// 命中时只给少量加分，不能盖过用户真正输入的那几个词。
type expansion struct {
	term   string
	weight float64
}

// expand 在当前索引的词表里为查询词生成扩展词。
//
// 只做两件事：领域同义词互扩、英文拼写变体（rdis → redis）。
// 每条候选都必须在倒排里真实存在，否则会白白拉大打分分母。
func (ix *Index) expand(terms []string) []expansion {
	seen := make(map[string]bool, len(terms)*4)
	for _, t := range terms {
		seen[t] = true
	}
	out := make([]expansion, 0, len(terms)*3)
	add := func(term string, weight float64) {
		if term == "" || seen[term] {
			return
		}
		if _, ok := ix.grams[term]; !ok {
			return
		}
		seen[term] = true
		out = append(out, expansion{term: term, weight: weight})
	}

	for _, t := range terms {
		for _, s := range synonymTable[t] {
			add(s, 0.85)
		}
	}
	// 只对拼错的英文词做编辑距离兜底；拼对的词不产生噪声候选。
	for _, t := range terms {
		if !asciiWord(t) || len(t) < 3 {
			continue
		}
		if _, exact := ix.grams[t]; exact {
			continue
		}
		for _, cand := range ix.editOneCandidates(t) {
			add(cand, 0.7)
		}
	}
	return out
}

// editOneCandidates 从索引词表里找与 s 编辑距离 ≤1 的英文词。
// 词表只有几百个英文 key，线性扫一遍比建索引更省事。
func (ix *Index) editOneCandidates(s string) []string {
	var out []string
	for cand := range ix.grams {
		if !asciiWord(cand) {
			continue
		}
		if diff := len(cand) - len(s); diff > 1 || diff < -1 {
			continue
		}
		if editWithinOne(s, cand) {
			out = append(out, cand)
		}
	}
	sort.Strings(out)
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

func asciiWord(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			continue
		}
		return false
	}
	return true
}

// editWithinOne 判断两个字符串是否只差一次插入/删除/替换。
func editWithinOne(a, b string) bool {
	if a == b {
		return false
	}
	if len(a) == len(b) {
		diff := 0
		for i := range a {
			if a[i] != b[i] {
				diff++
				if diff > 1 {
					return false
				}
			}
		}
		return diff == 1
	}
	short, long := a, b
	if len(a) > len(b) {
		short, long = b, a
	}
	i, j := 0, 0
	skipped := false
	for i < len(short) && j < len(long) {
		if short[i] == long[j] {
			i++
			j++
			continue
		}
		if skipped {
			return false
		}
		skipped = true
		j++
	}
	return true
}

// expandTerms 把扩展词去重后拼成词元列表，供打分阶段判定标题命中。
func expandTerms(exps []expansion) []string {
	out := make([]string, 0, len(exps))
	for _, e := range exps {
		out = append(out, e.term)
	}
	return dedup(out)
}
