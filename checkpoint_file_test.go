package reins_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neobinary997/reins"
)

func TestFileCheckpoints(t *testing.T) {
	ctx := context.Background()
	store := reins.FileCheckpoints{Dir: filepath.Join(t.TempDir(), "snapshots")}
	id := strings.Repeat("a", 64)
	if err := store.Save(ctx, id, []byte("snapshot")); err != nil {
		t.Fatal(err)
	}
	for path, mode := range map[string]os.FileMode{store.Dir: 0700, filepath.Join(store.Dir, id): 0600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != mode {
			t.Errorf("%s mode = %o, want %o", path, info.Mode().Perm(), mode)
		}
	}
	if err := store.Save(ctx, id, []byte("replacement")); !errors.Is(err, reins.ErrCheckpointUnavailable) {
		t.Fatalf("duplicate Save: %v", err)
	}
	for range 2 {
		data, err := store.Load(ctx, id)
		if err != nil || string(data) != "snapshot" {
			t.Fatalf("Load = %q, %v", data, err)
		}
	}
	const contenders = 16
	start := make(chan struct{})
	results := make(chan error, contenders)
	for range contenders {
		go func() {
			<-start
			results <- reins.FileCheckpoints{Dir: store.Dir}.Claim(ctx, id)
		}()
	}
	close(start)
	winners := 0
	for range contenders {
		err := <-results
		if err == nil {
			winners++
		} else if !errors.Is(err, reins.ErrCheckpointUnavailable) {
			t.Fatal(err)
		}
	}
	if winners != 1 {
		t.Fatalf("successful claims = %d", winners)
	}
	if _, err := store.Load(ctx, id); !errors.Is(err, reins.ErrCheckpointUnavailable) {
		t.Errorf("Load after Claim: %v", err)
	}
	if err := store.Save(ctx, id, nil); !errors.Is(err, reins.ErrCheckpointUnavailable) {
		t.Errorf("Save after Claim: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(store.Dir, id+".claimed"))
	if err != nil || string(data) != "snapshot" {
		t.Fatalf("claimed snapshot = %q, %v", data, err)
	}
}

func TestFileCheckpointsUnavailable(t *testing.T) {
	ctx := context.Background()
	store := reins.FileCheckpoints{Dir: t.TempDir()}
	id := strings.Repeat("a", 64)
	for _, invalid := range []string{"../" + id[:61], strings.ToUpper(id), id[:63], id + "a", "g" + id[:63]} {
		if err := store.Save(ctx, invalid, nil); !errors.Is(err, reins.ErrCheckpointUnavailable) {
			t.Errorf("Save(%q): %v", invalid, err)
		}
	}
	if err := (reins.FileCheckpoints{}).Save(ctx, id, nil); !errors.Is(err, reins.ErrCheckpointUnavailable) {
		t.Errorf("empty directory: %v", err)
	}
	if _, err := store.Load(ctx, id); !errors.Is(err, reins.ErrCheckpointUnavailable) {
		t.Errorf("missing Load: %v", err)
	}
	if err := store.Claim(ctx, id); !errors.Is(err, reins.ErrCheckpointUnavailable) {
		t.Errorf("missing Claim: %v", err)
	}
	if err := os.WriteFile(filepath.Join(store.Dir, id), nil, 0600); err != nil {
		t.Fatal(err)
	}
	broken := reins.FileCheckpoints{Dir: filepath.Join(store.Dir, id)}
	if _, err := broken.Load(ctx, id); !errors.As(err, new(*os.PathError)) {
		t.Errorf("I/O error: %v", err)
	}
}

func TestFileCheckpointsCanceled(t *testing.T) {
	store := reins.FileCheckpoints{Dir: t.TempDir()}
	id := strings.Repeat("a", 64)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := store.Save(ctx, id, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("Save: %v", err)
	}
	if err := store.Save(context.Background(), id, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(ctx, id); !errors.Is(err, context.Canceled) {
		t.Errorf("Load: %v", err)
	}
	if err := store.Claim(ctx, id); !errors.Is(err, context.Canceled) {
		t.Errorf("Claim: %v", err)
	}
	if err := store.Claim(context.Background(), id); err != nil {
		t.Fatal(err)
	}
}
