package workplaces

import (
	"path/filepath"
	"testing"
)

func TestStoreLifecycle(t *testing.T) {
	t.Setenv("INTERVIEW_DECK_CACHE", filepath.Join(t.TempDir(), "cache"))

	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if s.Current() == nil || s.Current().Name != "面试库" {
		t.Fatalf("default workplace missing: %+v", s)
	}

	if err := s.Create("项目 A", []string{"D:/notes/a"}); err != nil {
		t.Fatal(err)
	}
	if s.Active != "项目 A" || len(s.Current().Roots) != 1 {
		t.Fatalf("create failed: %+v", s.Current())
	}
	if err := s.AddRoot("项目 A", "D:/notes/b;"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddRoot("项目 A", "D:/notes/b"); err != nil {
		t.Fatal(err)
	}
	if len(s.Current().Roots) != 2 {
		t.Fatalf("duplicate root was added: %+v", s.Current().Roots)
	}

	if err := s.Switch("面试库"); err != nil {
		t.Fatal(err)
	}
	again, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if again.Active != "面试库" || len(again.Names()) != 2 {
		t.Fatalf("persistence failed: %+v", again)
	}
	for _, w := range again.List {
		if w.Name == "项目 A" && len(w.Roots) != 2 {
			t.Fatalf("roots not persisted: %+v", w.Roots)
		}
	}
}
