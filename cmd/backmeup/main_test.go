package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/d-Rickyy-b/backmeup/internal/config"
)

func TestHandleExcludeFileGlob(t *testing.T) {
	// Try to match a path with a single file glob
	paths := []string{
		"/home/test/file.png",
		"/home/test/path/file.png",
	}
	negativePaths := []string{
		"/home/test/file.jpg",
		"/home/test/path/test.exe",
	}
	pattern := "*.png"

	for _, path := range paths {
		matched := handleExclude(path, pattern)
		if !matched {
			t.Fatalf("Pattern '%s' did not match path '%s'", pattern, path)
		}
	}

	for _, path := range negativePaths {
		negMatched := handleExclude(path, pattern)
		if negMatched {
			t.Fatalf("Pattern '%s' did not match path '%s'", pattern, path)
		}
	}
}

func TestHandleExcludeSubDirectory(t *testing.T) {
	// Try to exclude any subdirectory called "test" and its content
	paths := []string{
		"/home/test/file.png",
		"/home/test/path/file.png",
	}
	pattern := "**/test/**"

	for _, path := range paths {
		matched := handleExclude(path, pattern)
		if !matched {
			t.Fatalf("Pattern '%s' did not match path '%s'", pattern, path)
		}
	}
}

func TestDirectoryOnlyExcludes(t *testing.T) {
	src := t.TempDir()
	for _, name := range []string{
		"test/ignore", "nested/test/also/ignore", "nested/cache-1/ignore",
		"nested/test.txt", "other/test", "other/cache-2", "keep",
	} {
		path := filepath.Join(src, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}

	unit := config.Unit{Excludes: []string{"test/", "cache-*/"}}
	files, err := getFiles(src, unit)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"keep", "nested/test.txt", "other/cache-2", "other/test"}
	if len(files) != len(want) {
		t.Fatalf("got %v, want only %v", files, want)
	}
	for i, name := range want {
		if files[i].Path != filepath.Join(src, name) {
			t.Errorf("got %q, want %q", files[i].Path, name)
		}
	}
	for pattern, want := range map[string]int{"*/": 1, "nested/test/": 6, "**/test/": 5} {
		files, err := getFiles(src, config.Unit{Excludes: []string{pattern}})
		if err != nil || len(files) != want {
			t.Errorf("%q: got %v, %v, want %d files", pattern, files, err, want)
		}
	}
}

func TestDirectoryOnlyTestPath(t *testing.T) {
	src := filepath.Join(t.TempDir(), "outside", "src")
	dir := filepath.Join(src, "test")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	unit := config.Unit{Sources: []string{src}, Excludes: []string{"test/", "outside/"}}

	for _, tc := range []struct {
		path string
		want bool
	}{
		{dir, true},
		{filepath.Join(dir, "file.txt"), true},
		{filepath.Join(src, "other", "test") + "/", true},
		{filepath.Join(src, "other", "test"), false},
		{filepath.Join(src, "kept.txt"), false},
	} {
		if got := excludedTestPath(tc.path, unit); got != tc.want {
			t.Errorf("test-path %q: got %t, want %t", tc.path, got, tc.want)
		}
	}
	unit.Sources = append(unit.Sources, dir)
	if excludedTestPath(filepath.Join(dir, "file.txt"), unit) {
		t.Error("the second source includes the file")
	}
}

func TestHandleExcludeExactMatch(t *testing.T) {
	path := "/home/test/file.png"
	pattern := "/home/test/file.png"

	matched := handleExclude(path, pattern)
	if !matched {
		t.Fatalf("Pattern '%s' did not match path '%s'", pattern, path)
	}
}

func TestHandleExcludeSingleWildcard(t *testing.T) {
	path := "/home/foo/bar/test/file.png"
	pattern := "/home/*/bar/test/file.png"

	matched := handleExclude(path, pattern)
	if !matched {
		t.Fatalf("Pattern '%s' did not match path '%s'", pattern, path)
	}
}

func TestHandleExcludeTwoWildcards(t *testing.T) {
	path := "/home/foo/bar/test/file.png"
	pattern := "/home/*/*/test/file.png"

	matched := handleExclude(path, pattern)
	if !matched {
		t.Fatalf("Pattern '%s' did not match path '%s'", pattern, path)
	}
}

func TestHandleExcludeDoubleWildcard(t *testing.T) {
	path := "/home/foo/bar/test/file.png"
	pattern := "/home/**/test/file.png"

	matched := handleExclude(path, pattern)
	if !matched {
		t.Fatalf("Pattern '%s' did not match path '%s'", pattern, path)
	}
}

func TestHandleExcludeDoubleWildcardFile(t *testing.T) {
	path := "/home/foo/bar/test/file.png"
	pattern := "/home/**"

	matched := handleExclude(path, pattern)
	if !matched {
		t.Fatalf("Pattern '%s' did not match path '%s'", pattern, path)
	}
}

func TestHandleExcludeDoubleWildcardAndWildcardFile(t *testing.T) {
	path := "/home/test/foo/file.png"
	pattern := "/home/**/*.png"

	matched := handleExclude(path, pattern)
	if !matched {
		t.Fatalf("Pattern '%s' did not match path '%s'", pattern, path)
	}

	negativePath := "/home/test/foo/file.jpg"
	negMatched := handleExclude(negativePath, pattern)
	if negMatched {
		t.Fatalf("Pattern '%s' matched path '%s'", pattern, path)
	}
}

func TestHandleExcludeDoubleWildcardAndPartialWildcardFile(t *testing.T) {
	paths := []string{
		"/home/test/foo/file.png",
		"/home/test/bar/file.png",
	}
	pattern := "/home/**/f*.png"

	for _, path := range paths {
		matched := handleExclude(path, pattern)
		if !matched {
			t.Fatalf("Pattern '%s' did not match path '%s'", pattern, path)
		}
	}

	negativePath := []string{
		"/home/test/foo/test.png",
		"/home/test/foo/asdf.png",
	}
	for _, negativePath := range negativePath {
		negMatched := handleExclude(negativePath, pattern)
		if negMatched {
			t.Fatalf("Pattern '%s' matched path '%s'", pattern, negativePath)
		}
	}
}

func TestHandleExcludeDoubleWildcardMultipleChildren(t *testing.T) {
	paths := []string{
		"/home/test1/path/file.png",
		"/home/test2/path/file.png",
	}
	pattern := "**/path/file.png"

	for _, path := range paths {
		matched := handleExclude(path, pattern)
		if !matched {
			t.Fatalf("Pattern '%s' did not match path '%s'", pattern, path)
		}
	}
}

func TestBackupWhenSourceDisappears(t *testing.T) {
	for _, format := range []string{"zip", "tar.gz"} {
		t.Run(format, func(t *testing.T) {
			src, dest := t.TempDir(), t.TempDir()
			for _, name := range []string{"a-missing", "z-saved"} {
				if err := os.WriteFile(filepath.Join(src, name), []byte(name), 0600); err != nil {
					t.Fatal(err)
				}
			}
			unit := config.Unit{Name: "sample", Destination: dest, ArchiveType: format}
			files, err := getFiles(src, unit)
			if err != nil || len(files) != 2 {
				t.Fatalf("scan: files=%v err=%v", files, err)
			}
			if err := os.Remove(filepath.Join(src, "a-missing")); err != nil {
				t.Fatal(err)
			}
			var output bytes.Buffer
			old := log.Writer()
			log.SetOutput(&output)
			t.Cleanup(func() { log.SetOutput(old) })
			err = writeBackup(files, unit, false)
			if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "a-missing") {
				t.Fatalf("expected missing source error, got %v", err)
			}
			if strings.Contains(output.String(), "Archive created successfully") {
				t.Errorf("partial archive reported as successful: %s", output.String())
			}
			entries, err := os.ReadDir(dest)
			if err != nil || len(entries) != 1 {
				t.Fatalf("outputs: %v, err=%v", entries, err)
			}
			archive := filepath.Join(dest, entries[0].Name())
			var name string
			var contents []byte
			switch format {
			case "zip":
				r, err := zip.OpenReader(archive)
				if err != nil {
					t.Fatal(err)
				}
				defer r.Close()
				if len(r.File) != 1 {
					t.Fatalf("archive contains %d files", len(r.File))
				}
				f := r.File[0]
				name = f.Name
				entry, err := f.Open()
				if err != nil {
					t.Fatal(err)
				}
				defer entry.Close()
				contents, err = io.ReadAll(entry)
				if err != nil {
					t.Fatal(err)
				}
			case "tar.gz":
				f, err := os.Open(archive)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				g, err := gzip.NewReader(f)
				if err != nil {
					t.Fatal(err)
				}
				defer g.Close()
				r := tar.NewReader(g)
				h, err := r.Next()
				if err != nil {
					t.Fatal(err)
				}
				name = h.Name
				contents, err = io.ReadAll(r)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = r.Next(); err != io.EOF {
					t.Fatalf("expected end of archive: %v", err)
				}
			}
			if filepath.Base(name) != "z-saved" || string(contents) != "z-saved" {
				t.Fatalf("unexpected backup entry %q with contents %q", name, contents)
			}
		})
	}
}
