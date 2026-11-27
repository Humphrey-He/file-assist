package imdex

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
	"unicode"
)

// Index 是二元组倒排索引。
//
// 为什么不用 SQLite 的 FTS5：它的 unicode61 分词器按空格切词，中文整段会被
// 当成一个 token，搜「事务」命中不到「分布式事务」；trigram 又搜不到 2 字词，
// 而中文关键词大量是 2 字。自己按二元组建索引，2 字、4 字、任意长度都能命中。
type Index struct {
	chunks []Chunk
	grams  map[string][]int32 // 二元组 → 块下标
	total  int                // 块总数，用于打分归一
}

// Hit 是一条搜索结果。
type Hit struct {
	Chunk      Chunk
	Score      float64
	Terms      int  // 命中的词元数
	TitleMatch bool // 命中的词元出现在文档标题或小节标题里
}

// NewIndex 为一批切块建索引。
func NewIndex(chunks []Chunk) *Index {
	ix := &Index{chunks: chunks, grams: make(map[string][]int32, len(chunks)*8), total: len(chunks)}
	for i := range chunks {
		seen := make(map[string]struct{}, 64)
		for _, t := range tokenize(chunks[i].DocTitle + " " + chunks[i].Section + " " + chunks[i].Body) {
			if _, dup := seen[t]; dup {
				continue
			}
			seen[t] = struct{}{}
			ix.grams[t] = append(ix.grams[t], int32(i))
		}
	}
	return ix
}

// NewIndexWith 复用已经建好的倒排，跳过重建。
//
// 重建一万多块要 1.1 秒，从磁盘读回来约 0.2 秒——交互式检索里这个差别
// 决定了「按回车立刻有结果」还是「等一下」。
func NewIndexWith(chunks []Chunk, grams map[string][]int32) *Index {
	if grams == nil {
		return NewIndex(chunks)
	}
	return &Index{chunks: chunks, grams: grams, total: len(chunks)}
}

// Grams 导出倒排表，供缓存落盘。
func (ix *Index) Grams() map[string][]int32 { return ix.grams }

// Len 返回块数。
func (ix *Index) Len() int { return len(ix.chunks) }

// Chunks 返回全部块，供统计和随机抽卡。
func (ix *Index) Chunks() []Chunk { return ix.chunks }

// tokenize 把文本切成词元：汉字按二元组，字母数字按整词。
//
//	"Redis 分布式事务" → ["redis" "分布" "布式" "式事" "事务"]
func tokenize(s string) []string {
	var (
		out []string
		buf []rune
	)
	flushWord := func() {
		if len(buf) > 0 {
			out = append(out, strings.ToLower(string(buf)))
			buf = buf[:0]
		}
	}
	prevHan := false
	var prev rune
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Han, r):
			flushWord()
			if prevHan {
				out = append(out, string([]rune{prev, r}))
			}
			prevHan = true
			prev = r
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if prevHan {
				prevHan = false
			}
			buf = append(buf, r)
		default:
			flushWord()
			prevHan = false
		}
	}
	flushWord()
	return out
}

// Search 按词元覆盖率排序，返回前 limit 条。
//
// 打分刻意做得简单：命中词元占比为主，标题命中与小节长度作修正。
// 语料只有两万块，复杂模型带来的提升远不如"能搜到"本身。
func (ix *Index) Search(query string, limit int) []Hit {
	return ix.SearchFormat(query, limit, "")
}

// SearchFormat 在 Search 的基础上按格式过滤（md / html / docx / doc）。
// 过滤放在打分之后、截断之前，保证 limit 拿到的确实是目标格式的前 N 条。
func (ix *Index) SearchFormat(query string, limit int, format string) []Hit {
	pq := ParseQuery(query)
	terms := dedup(tokenize(strings.Join(pq.Terms, " ")))
	// 短语也要贡献候选词元：只写 "精确短语" 时照样能命中倒排。
	for _, p := range pq.Phrases {
		terms = dedup(append(terms, tokenize(p)...))
	}
	terms = dedup(terms)
	if len(terms) == 0 {
		return nil
	}

	// 收集候选：出现在任意一个词元里的块
	counts := make(map[int32]int, 256)
	for _, t := range terms {
		for _, id := range ix.grams[t] {
			counts[id]++
		}
	}
	if len(counts) == 0 {
		return nil
	}

	hits := make([]Hit, 0, len(counts))
	for id, n := range counts {
		c := ix.chunks[id]
		if format != "" && c.Format != format {
			continue
		}
		if !pq.Match(c) {
			continue
		}
		coverage := float64(n) / float64(len(terms))

		// 标题命中额外加权：同样覆盖率下，标题写着的更可能就是要找的
		titleHit := 0
		secTokens := make(map[string]struct{}, 32)
		for _, t := range tokenize(c.Section) {
			secTokens[t] = struct{}{}
		}
		for _, t := range terms {
			if _, ok := secTokens[t]; ok {
				titleHit++
			}
		}

		// 分组判定比加权口径稍宽：文档标题也算标题，精确短语整体出现在
		// 标题里同样算。界面据此把「标题匹配」和「正文匹配」分成上下两栏。
		titleMatch := titleHit > 0
		if !titleMatch {
			headingTokens := make(map[string]struct{}, len(secTokens)+16)
			for _, t := range tokenize(c.DocTitle + " " + c.Section) {
				headingTokens[t] = struct{}{}
			}
			for _, t := range terms {
				if _, ok := headingTokens[t]; ok {
					titleMatch = true
					break
				}
			}
		}
		heading := strings.ToLower(c.DocTitle + " " + c.Section)
		for _, p := range pq.Phrases {
			if strings.Contains(heading, strings.ToLower(p)) {
				titleMatch = true
				break
			}
		}

		titleBoost := 0.0
		if titleHit > 0 {
			titleBoost = 0.35 * float64(titleHit) / float64(len(terms))
		}

		// 精确短语命中额外加权：比 bigram 覆盖率更能说明「就是这段」
		phraseBoost := 0.0
		if len(pq.Phrases) > 0 {
			lower := strings.ToLower(c.Section + "\n" + c.Body)
			hit := 0
			for _, p := range pq.Phrases {
				if strings.Contains(lower, strings.ToLower(p)) {
					hit++
				}
			}
			phraseBoost = 0.5 * float64(hit) / float64(len(pq.Phrases))
		}

		// 长度惩罚：同样的命中，短块更聚焦
		lengthPenalty := 1.0
		if n := runeLen(c.Body); n > 1200 {
			lengthPenalty = 1.0 / (1.0 + float64(n-1200)/4000.0)
		}

		hits = append(hits, Hit{
			Chunk:      c,
			Score:      (coverage + titleBoost + phraseBoost) * lengthPenalty,
			Terms:      n,
			TitleMatch: titleMatch,
		})
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Chunk.Path < hits[j].Chunk.Path
	})
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

func dedup(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := in[:0]
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// hashOf 是内容指纹，用于跨目录识别同一篇文档的副本。
func hashOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:16])
}
