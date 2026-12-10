package memory

import (
	"path/filepath"
	"sync"
	"testing"
)

func TestRememberSearch(t *testing.T) {
	m, err := Open(filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	_, _ = m.Remember("jim", "The API uses JWT tokens signed with RS256", "auth,api")
	_, _ = m.Remember("pam", "Deploys go through the staging cluster first", "deploy")
	_, _ = m.Remember("pam", "Café menu: lattes are free on Fridays", "")
	got, err := m.Search("jwt", 5)
	if err != nil || len(got) != 1 || got[0].Agent != "jim" || got[0].Snippet == "" {
		t.Fatalf("%v %+v", err, got)
	}
	if got, _ := m.Search("deploy*", 5); len(got) != 1 {
		t.Fatal("prefix", got)
	}
	if got, _ := m.Search("cafe", 5); len(got) != 1 {
		t.Fatal("diacritics", got)
	}
	// Broken FTS syntax falls back to words.
	if got, err := m.Search(`"unbalanced AND (`, 5); err != nil {
		t.Fatal(err, got)
	}
	if ok, _ := m.Forget("pam", 1); ok {
		t.Fatal("only the author forgets")
	}
	if ok, _ := m.Forget("jim", 1); !ok || m.Count() != 2 {
		t.Fatal("forget")
	}
	if got, _ := m.Search("jwt", 5); len(got) != 0 {
		t.Fatal("index updated on delete")
	}
}

func TestConcurrentWriters(t *testing.T) {
	p := filepath.Join(t.TempDir(), "memory.db")
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			m, err := Open(p)
			if err != nil {
				t.Error(err)
				return
			}
			defer m.Close()
			for j := 0; j < 10; j++ {
				if _, err := m.Remember("a", "note", ""); err != nil {
					t.Error(err)
				}
			}
		}(i)
	}
	wg.Wait()
	m, _ := Open(p)
	defer m.Close()
	if m.Count() != 40 {
		t.Fatal(m.Count())
	}
}
