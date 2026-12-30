package archiver

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"

	"github.com/cheggaaa/pb/v3"
	"github.com/d-Rickyy-b/backmeup/internal/config"
	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zip"
)

type BackupFileMetadata struct {
	Path           string
	BackupBasePath string
}

var currentUnitConfig config.Unit

// getPathInArchive returns the name under which a file is stored in the archive.
// Unless absolute paths are enabled, the name is relative to the parent directory of the backup source.
func getPathInArchive(filePath string, backupBasePath string) (string, error) {
	if currentUnitConfig.UseAbsolutePaths {
		return filePath, nil
	}

	// Resolve both paths first, so that sources such as "." or ".." don't lead to ".." in the archive
	absFilePath, err := filepath.Abs(filePath)
	if err != nil {
		return "", err
	}
	absBasePath, err := filepath.Abs(backupBasePath)
	if err != nil {
		return "", err
	}

	relPath, err := filepath.Rel(filepath.Dir(absBasePath), absFilePath)
	if err != nil {
		return "", err
	}

	return filepath.ToSlash(relPath), nil
}

func WriteArchive(backupArchivePath string, filesToBackup []BackupFileMetadata, unit config.Unit) error {
	currentUnitConfig = unit
	f, err := os.Create(backupArchivePath)
	if err != nil {
		return err
	}
	switch unit.ArchiveType {
	case "tar.gz":
		gw := gzip.NewWriter(f)
		tw := tar.NewWriter(gw)
		err = addFiles(filesToBackup, func(path, name string) error { return addFileToTar(tw, path, name) })
		err = errors.Join(err, tw.Close(), gw.Close())
	case "zip":
		zw := zip.NewWriter(f)
		err = addFiles(filesToBackup, func(path, name string) error { return addFileToZip(zw, path, name) })
		err = errors.Join(err, zw.Close())
	default:
		err = fmt.Errorf("can't handle archiver type %q", unit.ArchiveType)
	}
	return errors.Join(err, f.Close())
}

// Keep backing up readable files, but do not report an incomplete archive as successful.
func addFiles(files []BackupFileMetadata, add func(string, string) error) error {
	bar := pb.New(len(files))
	bar.SetMaxWidth(100)
	bar.Start()
	defer bar.Finish()

	var failures []error
	for _, file := range files {
		pathInArchive, err := getPathInArchive(file.Path, file.BackupBasePath)
		if err == nil {
			err = add(file.Path, pathInArchive)
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("adding %q: %w", file.Path, err))
		}
		bar.Increment()
	}
	return errors.Join(failures...)
}

func addFileToTar(tw *tar.Writer, path string, pathInArchive string) error {
	stat, statErr := os.Lstat(path)
	if statErr != nil {
		return statErr
	}
	var linkTarget string
	// Check if file is symlink
	if stat.Mode()&os.ModeSymlink != 0 {
		var err error
		linkTarget, err = os.Readlink(path)
		if err != nil {
			return fmt.Errorf("%s: readlink: %v", stat.Name(), err)
		}

		// In case the user wants to follow symlinks we eval the symlink target
		if currentUnitConfig.FollowSymlinks {
			linkTargetPath, evalSymlinkErr := filepath.EvalSymlinks(path)
			if evalSymlinkErr != nil {
				return evalSymlinkErr
			}

			linkTargetInfo, linkTargetStatErr := os.Stat(linkTargetPath)
			if linkTargetStatErr != nil {
				log.Printf("Can't access link target!")
				return linkTargetStatErr
			}

			if linkTargetInfo.Mode().IsRegular() {
				// If file is regular, we can simply replace the symlink with the actual file
				path = linkTargetPath
				linkTarget = ""
				stat = linkTargetInfo
			} else {
				log.Printf("Can't access link target. File is not regular!")
				return errors.New("file is not regular")
			}
		}
	}

	// Only regular files have content to copy. Opening a symlink would follow it and fail for dangling links.
	var file *os.File
	if stat.Mode().IsRegular() {
		var openErr error
		file, openErr = os.Open(path)
		if openErr != nil {
			return openErr
		}
		defer file.Close()
	}

	// now lets create the header as needed for this file within the tarball
	header, err := tar.FileInfoHeader(stat, filepath.ToSlash(linkTarget))
	if err != nil {
		return err
	}
	header.Name = pathInArchive

	// write the header to the tarball archiver
	if err := tw.WriteHeader(header); err != nil {
		return err
	}

	if file != nil {
		// copy the file data to the tarball
		_, err := io.Copy(tw, file)
		if err != nil {
			return fmt.Errorf("%s: copying contents: %w", file.Name(), err)
		}
	}

	return nil
}

func addFileToZip(zw *zip.Writer, path string, pathInArchive string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	if stat, err := file.Stat(); err == nil {
		header, headerErr := zip.FileInfoHeader(stat)
		if headerErr != nil {
			return headerErr
		}

		header.Method = zip.Deflate
		header.Name = pathInArchive
		// write the header to the zip archiver
		writer, headerErr := zw.CreateHeader(header)
		if headerErr != nil {
			return headerErr
		}
		// copy the file data to the zip
		if _, err := io.Copy(writer, file); err != nil {
			return err
		}
	} else {
		return err
	}

	return nil
}
