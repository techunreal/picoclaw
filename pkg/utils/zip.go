package utils

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sipeed/picoclaw/pkg/logger"
)

const (
	maxZipEntries    = 5000
	maxZipFileBytes  = 5 << 20
	maxZipTotalBytes = 200 << 20
)

// ExtractZipFile extracts a ZIP archive from disk to targetDir.
// It reads entries one at a time from disk, keeping memory usage minimal.
//
// Security: rejects path traversal attempts and symlinks, and limits the number of
// entries, the size of a file and the total size. The limits count the bytes that are
// written, not the sizes in the header. After an error nothing is left of what was
// extracted; a file that the archive replaced before the error is gone.
func ExtractZipFile(zipPath string, targetDir string) (err error) {
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("invalid ZIP: %w", err)
	}
	defer reader.Close()

	logger.DebugCF("zip", "Extracting ZIP", map[string]any{
		"zip_path":   zipPath,
		"target_dir": targetDir,
		"entries":    len(reader.File),
	})
	if len(reader.File) > maxZipEntries {
		return fmt.Errorf("zip has %d entries, at most %d are allowed", len(reader.File), maxZipEntries)
	}

	// Everything that did not exist before, parents first.
	var created []string
	defer func() {
		if err == nil {
			return
		}
		for _, path := range slices.Backward(created) {
			// A folder that holds something else stays, because Remove fails then.
			if removeErr := os.Remove(path); removeErr != nil && !os.IsNotExist(removeErr) {
				logger.WarnCF("zip", "Failed to remove an extracted path", map[string]any{
					"path":  path,
					"error": removeErr.Error(),
				})
			}
		}
	}()
	makeDir := func(dir string) error {
		var missing []string
		for current := dir; ; current = filepath.Dir(current) {
			if _, statErr := os.Lstat(current); !os.IsNotExist(statErr) || filepath.Dir(current) == current {
				break
			}
			missing = append(missing, current)
		}
		slices.Reverse(missing)
		created = append(created, missing...)
		return os.MkdirAll(dir, 0o755)
	}

	if err := makeDir(targetDir); err != nil {
		return fmt.Errorf("failed to create target dir: %w", err)
	}

	remaining := int64(maxZipTotalBytes)
	for _, f := range reader.File {
		// Path traversal protection.
		cleanName := filepath.Clean(f.Name)
		if strings.HasPrefix(cleanName, "..") || filepath.IsAbs(cleanName) {
			return fmt.Errorf("zip entry has unsafe path: %q", f.Name)
		}

		destPath := filepath.Join(targetDir, cleanName)

		// Double-check the resolved path is within target directory (defense-in-depth).
		targetDirClean := filepath.Clean(targetDir)
		if !strings.HasPrefix(filepath.Clean(destPath), targetDirClean+string(filepath.Separator)) &&
			filepath.Clean(destPath) != targetDirClean {
			return fmt.Errorf("zip entry escapes target dir: %q", f.Name)
		}

		// Reject any symlink.
		if f.FileInfo().Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("zip contains symlink %q; symlinks are not allowed", f.Name)
		}

		if f.FileInfo().IsDir() {
			if err := makeDir(destPath); err != nil {
				return err
			}
			continue
		}

		// Ensure parent directory exists.
		if err := makeDir(filepath.Dir(destPath)); err != nil {
			return err
		}
		if _, statErr := os.Lstat(destPath); os.IsNotExist(statErr) {
			created = append(created, destPath)
		}
		written, err := extractSingleFile(f, destPath, min(remaining, maxZipFileBytes))
		if err != nil {
			return err
		}
		remaining -= written
	}

	return nil
}

// extractSingleFile extracts one zip.File entry to destPath and returns its size.
func extractSingleFile(f *zip.File, destPath string, limit int64) (written int64, err error) {
	rc, err := f.Open()
	if err != nil {
		return 0, fmt.Errorf("failed to open zip entry %q: %w", f.Name, err)
	}
	defer rc.Close()

	outFile, err := os.Create(destPath)
	if err != nil {
		return 0, fmt.Errorf("failed to create file %q: %w", destPath, err)
	}
	defer func() {
		if closeErr := outFile.Close(); err == nil && closeErr != nil {
			err = fmt.Errorf("failed to close file %q: %w", destPath, closeErr)
		}
		if err != nil {
			_ = os.Remove(destPath)
		}
	}()

	written, err = io.Copy(outFile, io.LimitReader(rc, limit+1))
	if err != nil {
		return 0, fmt.Errorf("failed to extract %q: %w", f.Name, err)
	}
	if written > limit {
		if limit < maxZipFileBytes {
			return 0, fmt.Errorf("zip is larger than %d MB when extracted", maxZipTotalBytes>>20)
		}
		return 0, fmt.Errorf("zip entry %q is larger than %d MB", f.Name, maxZipFileBytes>>20)
	}
	return written, nil
}
