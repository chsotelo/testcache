package cache

import (
	"errors"
	"os"
	"slices"
	"testing"
	"time"
)

func TestLoadSets(t *testing.T) {
	t.Parallel()
	s := NewStore(t.TempDir(), t.TempDir())
	paths := []string{"src/a.ts", "src/b.ts"}
	id, err := s.SaveLoadSet(paths)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := s.SaveLoadSet(paths); err != nil || again != id {
		t.Fatalf("the same list must keep its id: %q %v", again, err)
	}
	if got, err := s.LoadLoadSet(id); err != nil || !slices.Equal(got, paths) {
		t.Fatalf("got %v %v", got, err)
	}

	if err := os.WriteFile(s.loadPath(id), []byte(`{"paths":["src/a.ts"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadLoadSet(id); !errors.Is(err, ErrLoadSetMissing) {
		t.Fatalf("a list that does not match its id must be refused: %v", err)
	}
	if _, err := s.LoadLoadSet(id); !errors.Is(err, ErrLoadSetMissing) {
		t.Fatalf("a missing list must be refused: %v", err)
	}

	if _, err := s.SaveLoadSet(paths); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RunGC(GCOptions{MaxAge: time.Hour, Now: time.Now().Add(2 * time.Hour), Blocking: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadLoadSet(id); !errors.Is(err, ErrLoadSetMissing) {
		t.Fatalf("gc must collect old lists: %v", err)
	}
}
