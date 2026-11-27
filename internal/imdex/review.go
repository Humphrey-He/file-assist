package imdex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Grade 是一次复习的自我评定。
type Grade int

const (
	Again Grade = iota // 没答上来，重新排到明天
	Hard               // 有印象但不牢，间隔减半
	Good               // 会了，间隔按等级递增
)

// ReviewState 记录一张卡片的复习进度。
//
// 以内容 hash 为键：文档改过之后 hash 会变，进度归零是合理的——内容变了
// 本来就该重新学，而不是继承一个已经不适用的"已掌握"。
type ReviewState struct {
	Hash     string `json:"hash"`
	Level    int    `json:"level"`     // 掌握等级 0-5，决定下次间隔
	Due      int64  `json:"due"`       // 下次到期，Unix 秒
	Reviews  int    `json:"reviews"`   // 累计复习次数
	Lapses   int    `json:"lapses"`    // 累计忘记次数
	LastSeen int64  `json:"last_seen"` // 上次复习时间
}

// ReviewDB 是全部复习进度。
type ReviewDB struct {
	Version int                     `json:"version"`
	States  map[string]*ReviewState `json:"states"`
	Weak    map[string]bool         `json:"weak"` // 按「不会」标记的卡片，进强化池
}

const reviewVersion = 1

// ReviewPath 返回复习记录文件位置，与索引缓存放同一处。
func ReviewPath() (string, error) {
	cp, err := CachePath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(cp), "review.json"), nil
}

// LoadReviews 读取复习记录；不存在则返回空库。
func LoadReviews() (*ReviewDB, error) {
	db := &ReviewDB{Version: reviewVersion, States: map[string]*ReviewState{}, Weak: map[string]bool{}}
	path, err := ReviewPath()
	if err != nil {
		return db, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return db, nil
	}
	if err := json.Unmarshal(raw, db); err != nil {
		return db, nil // 文件坏了就当没有，复习记录不值得为此中断
	}
	if db.States == nil {
		db.States = map[string]*ReviewState{}
	}
	if db.Weak == nil {
		db.Weak = map[string]bool{}
	}
	return db, nil
}

// Save 写回磁盘。
func (db *ReviewDB) Save() error {
	path, err := ReviewPath()
	if err != nil {
		return err
	}
	db.Version = reviewVersion
	raw, err := json.MarshalIndent(db, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// intervalFor 返回下次间隔（天）。
//
// 递增表按面试复习的节奏定：1、2、4、7、15、30 天。到 30 天基本算长期记住，
// 后面固定 30 天滚动，不再加倍——面试准备周期通常就一两个月。
func intervalFor(level int, grade Grade, prevDays int) int {
	switch grade {
	case Again:
		return 1
	case Hard:
		if prevDays/2 < 1 {
			return 1
		}
		return prevDays / 2
	}
	switch level {
	case 0:
		return 1
	case 1:
		return 2
	case 2:
		return 4
	case 3:
		return 7
	case 4:
		return 15
	default:
		return 30
	}
}

// Mark 记录一次复习结果并算出下次到期。
func (db *ReviewDB) Mark(hash string, grade Grade, now time.Time) ReviewState {
	st := db.States[hash]
	if st == nil {
		st = &ReviewState{Hash: hash}
		db.States[hash] = st
	}
	prev := 1
	if st.Due > 0 {
		prev = int(time.Unix(st.Due, 0).Sub(now).Hours() / 24)
		if prev < 1 {
			prev = 1
		}
	}

	switch grade {
	case Again:
		st.Level = 0
		st.Lapses++
		if db.Weak == nil {
			db.Weak = map[string]bool{}
		}
		db.Weak[hash] = true // 答不上来的卡片进强化池
	case Hard:
		// 等级不进不退：只是把间隔往回缩
	default:
		if st.Level < 5 {
			st.Level++
		}
		if st.Level >= 3 {
			delete(db.Weak, hash) // 连续答对到等级 3 就毕业
		}
	}

	days := intervalFor(st.Level, grade, prev)
	st.Reviews++
	st.LastSeen = now.Unix()
	st.Due = now.Add(time.Duration(days) * 24 * time.Hour).Unix()
	return *st
}

// DueHashes 返回到期（或因从未复习而视为到期）的卡片 hash。
func (db *ReviewDB) DueHashes(now time.Time) map[string]bool {
	out := make(map[string]bool, len(db.States))
	for h, st := range db.States {
		if st.Due <= now.Unix() {
			out[h] = true
		}
	}
	return out
}

// Summary 是复习面板要显示的计数。
type Summary struct {
	Tracked  int // 有复习记录的卡片
	Due      int // 今天到期
	Mastered int // 达到等级 4 以上
	Lapses   int // 累计忘记次数
	Weak     int // 强化池里还没毕业的卡片
}

// Summarize 按当前时间统计。
func (db *ReviewDB) Summarize(now time.Time) Summary {
	var s Summary
	s.Tracked = len(db.States)
	for _, st := range db.States {
		if st.Due <= now.Unix() {
			s.Due++
		}
		if st.Level >= 4 {
			s.Mastered++
		}
		s.Lapses += st.Lapses
	}
	for hash := range db.Weak {
		if st := db.States[hash]; st != nil && st.Level < 3 {
			s.Weak++
		}
	}
	return s
}
