package workplaces

import (
	"os"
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

func TestRenameWorkspace(t *testing.T) {
	t.Setenv("INTERVIEW_DECK_CACHE", filepath.Join(t.TempDir(), "cache"))

	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Create("项目 A", []string{"D:/notes/a"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Rename(" 项目 A ", "项目 B "); err != nil {
		t.Fatal(err)
	}
	if s.Active != "项目 B" || s.Current() == nil || len(s.Current().Roots) != 1 || s.Current().Roots[0] != "D:/notes/a" {
		t.Fatalf("rename did not preserve active workspace and roots: %+v", s)
	}
	if err := s.Rename("项目 B", "项目 B"); err != nil {
		t.Fatalf("renaming to the current name should be a no-op: %v", err)
	}
	if err := s.Rename("面试库", "已重命名"); err != os.ErrPermission {
		t.Fatalf("renaming default workspace error = %v, want %v", err, os.ErrPermission)
	}
	if err := s.Rename("项目 B", ""); err != os.ErrInvalid {
		t.Fatalf("empty new name error = %v, want %v", err, os.ErrInvalid)
	}
	if err := s.Create("已存在", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Rename("项目 B", "已存在"); err != os.ErrExist {
		t.Fatalf("duplicate new name error = %v, want %v", err, os.ErrExist)
	}

	again, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range again.List {
		if w.Name == "项目 B" && len(w.Roots) == 1 && w.Roots[0] == "D:/notes/a" {
			found = true
		}
	}
	if !found {
		t.Fatalf("renamed workspace was not persisted: %+v", again.List)
	}
}

func TestDeleteWorkspaceMaintainsActiveAndDefault(t *testing.T) {
	t.Setenv("INTERVIEW_DECK_CACHE", filepath.Join(t.TempDir(), "cache"))

	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("面试库"); err != os.ErrPermission {
		t.Fatalf("deleting default workspace error = %v, want %v", err, os.ErrPermission)
	}
	if err := s.Create("项目 A", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Create("项目 B", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("项目 A"); err != nil {
		t.Fatal(err)
	}
	if s.Active != "项目 B" || s.Current() == nil {
		t.Fatalf("deleting an inactive workspace changed active workspace: %+v", s)
	}
	if err := s.Delete("项目 B"); err != nil {
		t.Fatal(err)
	}
	if s.Active != "面试库" || s.Current() == nil || len(s.List) != 1 {
		t.Fatalf("deleting active workspace did not fall back to default: %+v", s)
	}
	if err := s.Delete("missing"); err != os.ErrNotExist {
		t.Fatalf("deleting unknown workspace error = %v, want %v", err, os.ErrNotExist)
	}

	again, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if again.Active != "面试库" || len(again.List) != 1 || again.Current() == nil {
		t.Fatalf("deletion result was not persisted: %+v", again)
	}

	last := &Store{Version: version, Active: "only", List: []Workplace{{Name: "only"}}}
	if err := last.Delete("only"); err != os.ErrInvalid {
		t.Fatalf("deleting last workspace error = %v, want %v", err, os.ErrInvalid)
	}
	if len(last.List) != 1 || last.Active != "only" {
		t.Fatalf("failed last-workspace deletion changed store: %+v", last)
	}
}

func TestRemoveRoot(t *testing.T) {
	t.Setenv("INTERVIEW_DECK_CACHE", filepath.Join(t.TempDir(), "cache"))

	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Create("项目 A", []string{"D:/notes/a", "D:/notes/b"}); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveRoot("项目 A", `d:\notes\A;`); err != nil {
		t.Fatal(err)
	}
	if roots := s.Current().Roots; len(roots) != 1 || roots[0] != "D:/notes/b" {
		t.Fatalf("root removal failed: %v", roots)
	}
	if err := s.RemoveRoot("项目 A", "D:/missing"); err != os.ErrNotExist {
		t.Fatalf("removing unknown root error = %v, want %v", err, os.ErrNotExist)
	}
	if err := s.RemoveRoot("missing", "D:/notes/b"); err != os.ErrNotExist {
		t.Fatalf("removing root from unknown workspace error = %v, want %v", err, os.ErrNotExist)
	}
	if err := s.RemoveRoot("项目 A", "D:/notes/b"); err != nil {
		t.Fatal(err)
	}
	if roots := s.Current().Roots; len(roots) != 0 {
		t.Fatalf("removing final root should leave an empty workspace, got %v", roots)
	}

	again, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if current := again.Current(); current == nil || current.Name != "项目 A" || len(current.Roots) != 0 {
		t.Fatalf("root removal was not persisted: %+v", again)
	}
}

func TestWorkspaceMutationsRollBackWhenSaveFails(t *testing.T) {
	blockedPath := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blockedPath, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("INTERVIEW_DECK_CACHE", blockedPath)

	s := &Store{Version: version, Active: "项目 A", List: []Workplace{
		{Name: "面试库", Roots: []string{"D:/interview"}},
		{Name: "项目 A", Roots: []string{"D:/notes/a"}},
	}}
	if err := s.Rename("项目 A", "项目 B"); err == nil {
		t.Fatal("Rename succeeded despite an unwritable cache path")
	}
	if s.Active != "项目 A" || s.List[1].Name != "项目 A" {
		t.Fatalf("failed rename was not rolled back: %+v", s)
	}
	if err := s.Delete("项目 A"); err == nil {
		t.Fatal("Delete succeeded despite an unwritable cache path")
	}
	if s.Active != "项目 A" || len(s.List) != 2 {
		t.Fatalf("failed delete was not rolled back: %+v", s)
	}
	if err := s.Create("项目 C", nil); err == nil {
		t.Fatal("Create succeeded despite an unwritable cache path")
	}
	if s.Active != "项目 A" || len(s.List) != 2 {
		t.Fatalf("failed create was not rolled back: %+v", s)
	}
	if err := s.Switch("面试库"); err == nil {
		t.Fatal("Switch succeeded despite an unwritable cache path")
	}
	if s.Active != "项目 A" {
		t.Fatalf("failed switch was not rolled back: active=%q", s.Active)
	}
	if err := s.AddRoot("项目 A", "D:/notes/b"); err == nil {
		t.Fatal("AddRoot succeeded despite an unwritable cache path")
	}
	if len(s.List[1].Roots) != 1 || s.List[1].Roots[0] != "D:/notes/a" {
		t.Fatalf("failed root addition was not rolled back: %v", s.List[1].Roots)
	}
	if err := s.RemoveRoot("项目 A", "D:/notes/a"); err == nil {
		t.Fatal("RemoveRoot succeeded despite an unwritable cache path")
	}
	if len(s.List[1].Roots) != 1 || s.List[1].Roots[0] != "D:/notes/a" {
		t.Fatalf("failed root removal was not rolled back: %+v", s.List[1])
	}
}
