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
	chunks  []Chunk
	grams   map[string][]int32 // 二元组 → 块下标
	total   int                // 块总数，用于打分归一
	review *ReviewBoost   // 复习状态带来的排序提权，nil 表示不启用
	dead   map[int32]bool // 增量更新后失效的块，检索时跳过
}

// maxExpandResults 是扩展词兜底召回的上限，防止拼音缩写把结果撑爆。
const maxExpandResults = 200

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

// NewIndexWithDead 复用倒排并标记增量更新中失效的块。
// 失效块留在切片里不删，避免重排所有 postings；检索和抽卡时统一跳过。
func NewIndexWithDead(chunks []Chunk, grams map[string][]int32, dead map[int32]bool) *Index {
	if grams == nil {
		return NewIndex(chunks)
	}
	return &Index{chunks: chunks, grams: grams, total: len(chunks) - len(dead), dead: dead}
}

// Grams 导出倒排表，供缓存落盘。
func (ix *Index) Grams() map[string][]int32 { return ix.grams }

// Len 返回有效块数。
func (ix *Index) Len() int { return ix.total }

// Chunks 返回有效块，供统计、复习和随机抽卡。
func (ix *Index) Chunks() []Chunk {
	if len(ix.dead) == 0 {
		return ix.chunks
	}
	out := make([]Chunk, 0, ix.total)
	for i := range ix.chunks {
		if !ix.dead[int32(i)] {
			out = append(out, ix.chunks[i])
		}
	}
	return out
}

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

	// 查询侧扩展：同义词、拼写变体、拼音首字母。不写回索引，
	// 扩展词命中只作兜底召回并给少量加分，不挤占原始词的分数。
	exps := ix.expand(terms)
	extra := expandTerms(exps)
	searchTerms := dedup(append(append([]string{}, terms...), extra...))

	counts := make(map[int32]int, 256)
	extraCounts := make(map[int32]float64, 256)
	for _, t := range terms {
		for _, id := range ix.grams[t] {
			if ix.dead[id] {
				continue
			}
			counts[id]++
		}
	}
	for _, e := range exps {
		for _, id := range ix.grams[e.term] {
			if ix.dead[id] {
				continue
			}
			extraCounts[id] += e.weight
		}
	}
	if len(counts) == 0 && len(extraCounts) == 0 {
		return nil
	}

	ids := make(map[int32]struct{}, len(counts)+len(extraCounts))
	for id := range counts {
		ids[id] = struct{}{}
	}
	// 原始词命中不多时让扩展词兜底召回（拼音缩写、拼写错误），但限量，
	// 否则一个常见缩写会扩出几千条噪声把精确命中淹掉。
	if len(counts) <= 3 && len(extraCounts) > 0 {
		extraIDs := make([]int32, 0, len(extraCounts))
		for id := range extraCounts {
			extraIDs = append(extraIDs, id)
		}
		sort.Slice(extraIDs, func(i, j int) bool {
			if extraCounts[extraIDs[i]] != extraCounts[extraIDs[j]] {
				return extraCounts[extraIDs[i]] > extraCounts[extraIDs[j]]
			}
			return extraIDs[i] < extraIDs[j]
		})
		if len(extraIDs) > maxExpandResults {
			extraIDs = extraIDs[:maxExpandResults]
		}
		for _, id := range extraIDs {
			ids[id] = struct{}{}
		}
	}

	hits := make([]Hit, 0, len(ids))
	for id := range ids {
		n := counts[id]
		c := ix.chunks[id]
		if format != "" && c.Format != format {
			continue
		}
		if !pq.Match(c) {
			continue
		}
		coverage := float64(n) / float64(len(terms))

		// 扩展词命中只加少量分，避免同义词把不相关结果顶到前面
		expandBoost := 0.0
		if len(exps) > 0 {
			expandBoost = 0.3 * extraCounts[id] / float64(len(exps))
		}

		// 标题命中额外加权：同样覆盖率下，标题写着的更可能就是要找的
		titleHit := 0
		secTokens := make(map[string]struct{}, 32)
		for _, t := range tokenize(c.Section) {
			secTokens[t] = struct{}{}
		}
		for _, t := range searchTerms {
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
			for _, t := range searchTerms {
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
			titleBoost = 0.35 * float64(titleHit) / float64(len(searchTerms))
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

		// 复习加权：强化池和今日到期的卡片在同等相关性下优先出现。
		reviewBoost := 0.0
		if ix.review != nil {
			reviewBoost = ix.review.score(id, c.Hash)
		}

		// 长度惩罚：同样的命中，短块更聚焦
		lengthPenalty := 1.0
		if n := runeLen(c.Body); n > 1200 {
			lengthPenalty = 1.0 / (1.0 + float64(n-1200)/4000.0)
		}

		hits = append(hits, Hit{
			Chunk:      c,
			Score:      (coverage + titleBoost + phraseBoost + expandBoost + reviewBoost) * lengthPenalty,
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
