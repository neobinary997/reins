//go:build go1.24

package reins_test

import (
	"embed"
	"go/build"
	"io"
	"io/fs"
	"path"
	"runtime/debug"
	"strings"
	"testing"
)

// Embed the build's view of the SDK sources, including overlays. Their
// contents then participate in the test cache key even for unrelated packages.
//
//go:embed *.go internal/loop/*.go model/*.go trace/*.go eval/*.go providers/openai/*.go
var sdkSources embed.FS

func sdkImports(t *testing.T, dir string) []string {
	t.Helper()
	ctx := build.Default
	// The command line can override GOFLAGS. Use the flags recorded in the
	// test binary instead of launching another Go command with different flags.
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			switch setting.Key {
			case "-tags":
				ctx.BuildTags = append(ctx.BuildTags, strings.Split(setting.Value, ",")...)
			case "-race", "-msan", "-asan":
				if setting.Value == "true" {
					ctx.BuildTags = append(ctx.BuildTags, strings.TrimPrefix(setting.Key, "-"))
				}
			case "CGO_ENABLED":
				ctx.CgoEnabled = setting.Value == "1"
			}
		}
	}
	ctx.JoinPath = path.Join
	ctx.OpenFile = func(name string) (io.ReadCloser, error) { return sdkSources.Open(name) }
	ctx.IsDir = func(dir string) bool {
		info, err := fs.Stat(sdkSources, dir)
		return err == nil && info.IsDir()
	}
	ctx.ReadDir = func(dir string) ([]fs.FileInfo, error) {
		entries, err := sdkSources.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		var files []fs.FileInfo
		for _, entry := range entries {
			if entry.IsDir() || strings.HasSuffix(entry.Name(), "_test.go") {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				return nil, err
			}
			files = append(files, info)
		}
		return files, nil
	}
	p, err := ctx.ImportDir(dir, 0)
	if err != nil {
		t.Fatalf("inspect %s: %v", dir, err)
	}
	return p.Imports
}
