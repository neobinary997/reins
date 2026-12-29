package reins

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// FileCheckpoints stores snapshots in a trusted private directory on a local
// filesystem that supports hard links. Keep claimed snapshots for inspection.
type FileCheckpoints struct {
	Dir string
}

func (s FileCheckpoints) path(ctx context.Context, id string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.TrimSpace(s.Dir) == "" || len(id) != 64 || strings.Trim(id, "0123456789abcdef") != "" {
		return "", ErrCheckpointUnavailable
	}
	path := filepath.Join(s.Dir, id)
	if _, err := os.Lstat(path + ".claimed"); err == nil {
		return "", ErrCheckpointUnavailable
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return path, nil
}

// Save publishes a complete snapshot without replacing an existing one.
func (s FileCheckpoints) Save(ctx context.Context, id string, data []byte) error {
	path, err := s.path(ctx, id)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.Dir, ".checkpoint-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	err = os.Link(f.Name(), path)
	if errors.Is(err, os.ErrExist) {
		return ErrCheckpointUnavailable
	}
	return err
}

// Load reads an unclaimed snapshot without consuming it.
func (s FileCheckpoints) Load(ctx context.Context, id string) ([]byte, error) {
	path, err := s.path(ctx, id)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrCheckpointUnavailable
	}
	return data, err
}

// Claim consumes a snapshot once across processes. Keeping the original name
// occupied prevents a concurrent Save from publishing the same ID again.
func (s FileCheckpoints) Claim(ctx context.Context, id string) error {
	path, err := s.path(ctx, id)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	err = os.Link(path, path+".claimed")
	if errors.Is(err, os.ErrExist) || errors.Is(err, os.ErrNotExist) {
		return ErrCheckpointUnavailable
	}
	return err
}
