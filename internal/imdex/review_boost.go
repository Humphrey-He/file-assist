package imdex

import (
	"sort"
	"time"
)

// ReviewBoost 把复习状态折进检索排序。
//
// 两条路径：卡片本身在强化池/今日到期时直接提权；从这些卡片标题里抽出的
// 高频词元对应的整批文档也轻度提权——这样搜同一主题时，薄弱环节相关的
// 材料会先出现。postings 在构建时算好，检索时只是一次 map 查询。
type ReviewBoost struct {
	weakHash map[string]bool
	dueHash  map[string]bool
	postings map[int32]float64
}

// NewReviewBoost 根据复习记录构造提权表。
func NewReviewBoost(ix *Index, db *ReviewDB) *ReviewBoost {
	rb := &ReviewBoost{
		weakHash: make(map[string]bool),
		dueHash:  make(map[string]bool),
		postings: make(map[int32]float64),
	}
	if db == nil || ix == nil {
		return rb
	}
	now := time.Now().Unix()
	topicCount := make(map[string]int)
	for i := range ix.chunks {
		c := &ix.chunks[i]
		switch {
		case db.Weak[c.Hash]:
			rb.weakHash[c.Hash] = true
			for _, t := range dedup(tokenize(c.DocTitle + " " + c.Section)) {
				if len([]rune(t)) >= 2 {
					topicCount[t]++
				}
			}
		default:
			if st := db.States[c.Hash]; st != nil && st.Due <= now {
				rb.dueHash[c.Hash] = true
			}
		}
	}

	type topic struct {
		term string
		n    int
	}
	list := make([]topic, 0, len(topicCount))
	for term, n := range topicCount {
		list = append(list, topic{term: term, n: n})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].n != list[j].n {
			return list[i].n > list[j].n
		}
		return list[i].term < list[j].term
	})
	if len(list) > 24 {
		list = list[:24]
	}
	if len(list) > 0 {
		max := float64(list[0].n)
		for _, t := range list {
			w := 0.12 * float64(t.n) / max
			for _, id := range ix.grams[t.term] {
				rb.postings[id] += w
			}
		}
	}
	return rb
}

// score 返回某块因复习状态获得的加分。
//
// 主题提权单独封顶：同一个薄弱主题下的所有卡片都该靠前，但如果连同卡片
// 自身的提权一起封顶，强化池里那张就和其它卡片同分，失去区分度。
func (rb *ReviewBoost) score(id int32, hash string) float64 {
	s := rb.postings[id]
	if s > 0.3 {
		s = 0.3
	}
	if rb.weakHash[hash] {
		s += 0.26
	}
	if rb.dueHash[hash] {
		s += 0.08
	}
	return s
}

// ApplyReview 把复习提权装到索引上；没有复习记录时是空操作。
// 三个入口（CLI / GUI / MCP）都在建好 Index 后调一次。
func (ix *Index) ApplyReview(db *ReviewDB) {
	if ix == nil {
		return
	}
	ix.review = NewReviewBoost(ix, db)
}
