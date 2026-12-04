package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

func TestNewItemsGetDistinctNumbersEvenAtOnce(t *testing.T) {
	b := workspaceBacklog(t.TempDir())
	var wg sync.WaitGroup
	ids := make(chan int, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			it, err := b.New("Item", "feature", "small", []string{"proj"})
			if err != nil {
				t.Error(err)
			}
			ids <- it.ID
		}()
	}
	wg.Wait()
	close(ids)
	var got []int
	for id := range ids {
		got = append(got, id)
	}
	sort.Ints(got)
	for i, id := range got {
		if id != i+1 {
			t.Fatalf("numbers %v, want 1 to 20 once each", got)
		}
	}
	items, _ := b.List()
	if len(items) != 20 {
		t.Fatalf("%d items listed, want 20", len(items))
	}
	it := items[4]
	if filepath.Base(it.Dir) != "0005-item" || it.Approved || it.Stage("") != stageAwaiting {
		t.Errorf("item 5: %+v", it)
	}
	if raw, _ := os.ReadFile(it.Doc(planDoc)); string(raw) != "# Item\n" {
		t.Errorf("plan.md = %q", raw)
	}
}

func TestNewRefusesWhatItCantFile(t *testing.T) {
	b := workspaceBacklog(t.TempDir())
	for _, c := range []struct {
		title, kind, size string
		projects          []string
	}{{"", "feature", "", []string{"p"}}, {"T", "epic", "", []string{"p"}}, {"T", "", "huge", []string{"p"}}, {"T", "", "", nil}} {
		if _, err := b.New(c.title, c.kind, c.size, c.projects); err == nil {
			t.Errorf("New(%+v) filed it", c)
		}
	}
}

func TestFindByNumberOrOldProjectNumber(t *testing.T) {
	b := workspaceBacklog(t.TempDir())
	b.New("One", "", "", []string{"a"})
	it, _ := b.New("Two", "", "", []string{"a"})
	b.Update(it.ID, func(it *Item) error { it.Legacy = []string{"onboarding#11"}; return nil })
	for _, ref := range []string{"2", "#2", "0002", "onboarding#11"} {
		if got, ok := b.Find(ref); !ok || got.Title != "Two" {
			t.Errorf("Find(%q) = %+v, %v", ref, got, ok)
		}
	}
	for _, ref := range []string{"3", "thirdparty#11", "11", "x"} {
		if _, ok := b.Find(ref); ok {
			t.Errorf("Find(%q) found an item", ref)
		}
	}
}

func TestAnItemIsDoneOnceEveryProjectsBuildLanded(t *testing.T) {
	b := workspaceBacklog(t.TempDir())
	it, _ := b.New("Both", "feature", "", []string{"a", "b"})
	it, _ = b.Update(it.ID, func(it *Item) error { it.Approved = true; it.Projects[0].Done = true; return nil })
	if it.Stage("") != stageQueued || it.Stage("a") != stageDone || it.Stage("b") != stageQueued {
		t.Errorf("one of two built: %v, a %v, b %v", it.Stage(""), it.Stage("a"), it.Stage("b"))
	}
	it, _ = b.Update(it.ID, func(it *Item) error { it.Projects[1].Done = true; return nil })
	if it.Stage("") != stageDone {
		t.Errorf("both built: %v", it.Stage(""))
	}
	if mine, _ := b.ListFor("b"); len(mine) != 1 {
		t.Errorf("b lists %d items", len(mine))
	}
	if mine, _ := b.ListFor("c"); len(mine) != 0 {
		t.Errorf("c lists %d items", len(mine))
	}
}

func TestCommitRecordsOnlyTheGivenPathsInAWorkspaceRepo(t *testing.T) {
	ws := t.TempDir()
	b := workspaceBacklog(ws)
	it, _ := b.New("Untracked workspace", "", "", []string{"a"})
	if err := b.Commit("no repo", it.Dir); err != nil {
		t.Fatalf("outside a repo: %v", err)
	}

	for _, args := range [][]string{{"init", "-q"}, {"config", "user.email", "t@x"}, {"config", "user.name", "t"}, {"config", "commit.gpgsign", "false"}} {
		exec.Command("git", append([]string{"-C", ws}, args...)...).Run()
	}
	os.WriteFile(filepath.Join(ws, "notes.txt"), []byte("mine\n"), 0o644)
	if err := b.Commit("backlog: #1", it.Dir); err != nil {
		t.Fatal(err)
	}
	files, _ := exec.Command("git", "-C", ws, "show", "--name-only", "--format=%s", "HEAD").Output()
	want := "backlog: #1\n\n.backlog/items/0001-untracked-workspace/item.yaml\n.backlog/items/0001-untracked-workspace/plan.md"
	if strings.TrimSpace(string(files)) != want {
		t.Errorf("commit:\n%s\nwant\n%s", files, want)
	}
	if err := b.Commit("backlog: nothing new", it.Dir); err != nil {
		t.Errorf("an unchanged item: %v", err)
	}
	if st, _ := exec.Command("git", "-C", ws, "status", "--porcelain").Output(); !strings.Contains(string(st), "?? notes.txt") {
		t.Errorf("status after commits:\n%s", st)
	}
}
