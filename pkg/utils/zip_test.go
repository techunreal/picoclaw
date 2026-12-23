package utils

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"fmt"
	"hash/crc32"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestZip(t *testing.T, fill func(*zip.Writer)) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.zip")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	fill(writer)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func addZipFile(t *testing.T, writer *zip.Writer, name string, data []byte) {
	t.Helper()
	entry, err := writer.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write(data); err != nil {
		t.Fatal(err)
	}
}

func listTree(t *testing.T, root string) []string {
	t.Helper()
	var names []string
	_ = filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err == nil && path != root {
			rel, _ := filepath.Rel(root, path)
			names = append(names, filepath.ToSlash(rel))
		}
		return nil
	})
	return names
}

func TestExtractZipFileLimits(t *testing.T) {
	chunk := make([]byte, 5<<20)
	total := func(count int) func(*zip.Writer) {
		return func(writer *zip.Writer) {
			for i := range count {
				addZipFile(t, writer, fmt.Sprintf("dir%d/data.bin", i), chunk)
			}
		}
	}
	entries := func(count int) func(*zip.Writer) {
		return func(writer *zip.Writer) {
			for i := range count {
				addZipFile(t, writer, fmt.Sprintf("f%d", i), nil)
			}
		}
	}
	for name, test := range map[string]struct {
		fill func(*zip.Writer)
		ok   bool
	}{
		"more than 200 MB":       {total(41), false},
		"more than 5000 entries": {entries(5001), false},
		"bad entry at the end": {func(writer *zip.Writer) {
			addZipFile(t, writer, "a/b/c.txt", []byte("x"))
			addZipFile(t, writer, "../evil.txt", []byte("x"))
		}, false},
		"normal": {total(2), true},
	} {
		t.Run(name, func(t *testing.T) {
			archive := writeTestZip(t, test.fill)
			parent := t.TempDir()

			target := filepath.Join(parent, "new")
			err := ExtractZipFile(archive, target)
			if (err == nil) != test.ok {
				t.Fatalf("error = %v", err)
			}
			if test.ok {
				return
			}
			if left := listTree(t, parent); len(left) != 0 {
				t.Errorf("%d files or folders are left, first: %s", len(left), left[0])
			}

			// What was in the folder before stays.
			existing := filepath.Join(parent, "existing")
			if err := os.MkdirAll(filepath.Join(existing, "a"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(existing, "a", "mine.txt"), []byte("mine"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := ExtractZipFile(archive, existing); err == nil {
				t.Fatal("no error")
			}
			if left := strings.Join(listTree(t, existing), " "); left != "a a/mine.txt" {
				t.Errorf("left: %.200s", left)
			}
		})
	}
}

// The size in the header is chosen by whoever made the file.
func TestExtractZipFileDoesNotTrustHeaderSize(t *testing.T) {
	data := make([]byte, 6<<20)
	var packed bytes.Buffer
	deflate, _ := flate.NewWriter(&packed, flate.BestCompression)
	_, _ = deflate.Write(data)
	_ = deflate.Close()
	archive := writeTestZip(t, func(writer *zip.Writer) {
		entry, err := writer.CreateRaw(&zip.FileHeader{
			Name: "small.bin", Method: zip.Deflate, CRC32: crc32.ChecksumIEEE(data),
			CompressedSize64: uint64(packed.Len()), UncompressedSize64: 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = entry.Write(packed.Bytes())
	})
	parent := t.TempDir()
	if err := ExtractZipFile(archive, filepath.Join(parent, "out")); err == nil {
		t.Error("a file with a false size was accepted")
	}
	if left := listTree(t, parent); len(left) != 0 {
		t.Errorf("left: %v", left)
	}
}
