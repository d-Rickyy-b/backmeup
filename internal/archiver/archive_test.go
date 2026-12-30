package archiver

import (
	"archive/tar"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/d-Rickyy-b/backmeup/internal/config"
	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zip"
)

func TestGetPathInArchive(t *testing.T) {
	workDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	workDirName := filepath.Base(workDir)
	parentDirName := filepath.Base(filepath.Dir(workDir))

	tests := []struct {
		name, filePath, basePath, want string
	}{
		{"nested source", "/home/user/src/a.txt", "/home/user/src", "src/a.txt"},
		{"source below root", "/etc/a/b", "/etc", "etc/a/b"},
		{"root source", "/etc/hosts", "/", "etc/hosts"},
		{"single file source", "/etc/hosts", "/etc/hosts", "hosts"},
		{"parent path repeated", "/tmp/src/sub/tmp/a.txt", "/tmp/src", "src/sub/tmp/a.txt"},
		{"relative source", "data/.env", "data", "data/.env"},
		{"current directory", "a.txt", ".", workDirName + "/a.txt"},
		{"parent directory", "../a.txt", "..", parentDirName + "/a.txt"},
	}

	currentUnitConfig = config.Unit{UseAbsolutePaths: false}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := getPathInArchive(filepath.FromSlash(tt.filePath), filepath.FromSlash(tt.basePath))
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestGetPathInArchiveAbsolute(t *testing.T) {
	currentUnitConfig = config.Unit{UseAbsolutePaths: true}
	got, err := getPathInArchive("/etc/hosts", "/etc")
	if err != nil {
		t.Fatal(err)
	}
	if got != "/etc/hosts" {
		t.Errorf("got %q, want the unchanged path", got)
	}
}

func TestWriteArchiveRelativeNames(t *testing.T) {
	tmpDir := t.TempDir()
	srcDir := filepath.Join(tmpDir, "src")
	if err := os.Mkdir(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(srcDir, "hello.txt")
	if err := os.WriteFile(filePath, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	files := []BackupFileMetadata{{Path: filePath, BackupBasePath: srcDir}}

	tarPath := filepath.Join(tmpDir, "out.tar.gz")
	if err := WriteArchive(tarPath, files, config.Unit{ArchiveType: "tar.gz"}); err != nil {
		t.Fatal(err)
	}
	headers := readTarHeaders(t, tarPath)
	if len(headers) != 1 || headers[0].Name != "src/hello.txt" {
		t.Errorf("unexpected tar entries: %+v", headers)
	}

	zipPath := filepath.Join(tmpDir, "out.zip")
	if err := WriteArchive(zipPath, files, config.Unit{ArchiveType: "zip"}); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	if len(zr.File) != 1 || zr.File[0].Name != "src/hello.txt" {
		t.Errorf("unexpected zip entries: %+v", zr.File)
	}
}

func TestWriteArchiveDanglingSymlink(t *testing.T) {
	tmpDir := t.TempDir()
	srcDir := filepath.Join(tmpDir, "src")
	if err := os.Mkdir(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(srcDir, "dangling")
	if err := os.Symlink("missing", link); err != nil {
		t.Skipf("can't create symlinks: %v", err)
	}
	files := []BackupFileMetadata{{Path: link, BackupBasePath: srcDir}}
	archivePath := filepath.Join(tmpDir, "out.tar.gz")

	if err := WriteArchive(archivePath, files, config.Unit{ArchiveType: "tar.gz"}); err != nil {
		t.Fatal(err)
	}
	headers := readTarHeaders(t, archivePath)
	if len(headers) != 1 {
		t.Fatalf("got %d entries, want 1", len(headers))
	}
	if h := headers[0]; h.Name != "src/dangling" || h.Typeflag != tar.TypeSymlink || h.Linkname != "missing" {
		t.Errorf("unexpected symlink entry: %+v", h)
	}

	// When symlinks are followed there is no content to archive, so this must still be reported
	if err := WriteArchive(archivePath, files, config.Unit{ArchiveType: "tar.gz", FollowSymlinks: true}); err == nil {
		t.Error("expected an error when following a dangling symlink")
	}
}

func readTarHeaders(t *testing.T, path string) []*tar.Header {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gr.Close()

	var headers []*tar.Header
	tr := tar.NewReader(gr)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return headers
		}
		if err != nil {
			t.Fatal(err)
		}
		headers = append(headers, header)
	}
}
