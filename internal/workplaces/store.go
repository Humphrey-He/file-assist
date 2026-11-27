// Package workplaces 管理 interview-deck 的文档工作区。
//
// 一个 workplace 有名字和若干个文件夹根；索引按 workplace 隔离缓存，
// 切换时只重建当前工作区的索引，不用每次从命令行指定一个全局目录。
package workplaces

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

const version = 1

// Workplace 是一个具名的扫描范围。
type Workplace struct {
	Name  string   `json:"name"`
	Roots []string `json:"roots"`
}

// Store 是持久化到 .cache/workplaces.json 的全部工作区。
type Store struct {
	Version int         `json:"version"`
	Active  string      `json:"active"`
	List    []Workplace `json:"list"`
}

// Path 返回工作区配置文件的位置。跟索引缓存共用一个目录，不写 C 盘。
func Path() string {
	dir := ".cache"
	if env := os.Getenv("INTERVIEW_DECK_CACHE"); env != "" {
		dir = env
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	return filepath.Join(abs, "workplaces.json")
}

// Load 读配置；文件不存在或损坏时回落到默认工作区。
func Load() (*Store, error) {
	raw, err := os.ReadFile(Path())
	if err == nil {
		var s Store
		if e := json.Unmarshal(raw, &s); e == nil && s.Version == version && len(s.List) > 0 {
			if s.Current() == nil {
				s.Active = s.List[0].Name
			}
			return &s, nil
		}
	}
	return &Store{Version: version, Active: "面试库", List: []Workplace{
		{Name: "面试库", Roots: []string{"D:/面试用"}},
	}}, nil
}

// Save 原子落盘。
func (s *Store) Save() error {
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	p := Path()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// Current 返回当前工作区。
func (s *Store) Current() *Workplace {
	for i := range s.List {
		if s.List[i].Name == s.Active {
			return &s.List[i]
		}
	}
	return nil
}

// Names 返回所有工作区名字，供切换下拉使用。
func (s *Store) Names() []string {
	out := make([]string, 0, len(s.List))
	for _, w := range s.List {
		out = append(out, w.Name)
	}
	return out
}

// Switch 切换当前工作区并落盘。
func (s *Store) Switch(name string) error {
	for _, w := range s.List {
		if w.Name == name {
			s.Active = name
			return s.Save()
		}
	}
	return os.ErrNotExist
}

// Create 新建一个具名工作区；名字不能重复，roots 可以是空列表，之后再添加。
func (s *Store) Create(name string, roots []string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return os.ErrInvalid
	}
	for _, w := range s.List {
		if w.Name == name {
			return os.ErrExist
		}
	}
	clean := make([]string, 0, len(roots))
	for _, r := range roots {
		if r = strings.TrimSpace(r); r != "" {
			clean = append(clean, filepath.ToSlash(r))
		}
	}
	s.List = append(s.List, Workplace{Name: name, Roots: clean})
	s.Active = name
	return s.Save()
}

// AddRoot 给指定工作区添加一个文件夹根，重复路径忽略。
func (s *Store) AddRoot(name, root string) error {
	root = strings.Trim(strings.TrimSpace(root), "; ")
	if root == "" {
		return os.ErrInvalid
	}
	for i := range s.List {
		if s.List[i].Name != name {
			continue
		}
		root = filepath.ToSlash(root)
		for _, existing := range s.List[i].Roots {
			if strings.EqualFold(existing, root) {
				return nil
			}
		}
		s.List[i].Roots = append(s.List[i].Roots, root)
		return s.Save()
	}
	return os.ErrNotExist
}
