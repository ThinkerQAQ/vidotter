package maint

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestExtractTarGzipStripOneAcceptsTopLevelDirectory(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(root, "source.tar.gz")
	file, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(file)
	tarWriter := tar.NewWriter(gz)
	entries := []struct {
		name string
		kind byte
		body string
	}{
		{"FFmpeg-n8.1.2/", tar.TypeDir, ""},
		{"FFmpeg-n8.1.2/libavutil/", tar.TypeDir, ""},
		{"FFmpeg-n8.1.2/configure", tar.TypeReg, "#!/bin/sh\n"},
	}
	for _, entry := range entries {
		h := &tar.Header{Name: entry.name, Typeflag: entry.kind, Mode: 0o755, Size: int64(len(entry.body))}
		if err := tarWriter.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if entry.body != "" {
			if _, err := tarWriter.Write([]byte(entry.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	destination := filepath.Join(root, "extracted")
	if err := extractTarGzipStripOne(archive, destination); err != nil {
		t.Fatalf("extract archive: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(destination, "configure"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "#!/bin/sh\n" {
		t.Fatalf("unexpected configure content %q", data)
	}
	if info, err := os.Stat(filepath.Join(destination, "libavutil")); err != nil || !info.IsDir() {
		t.Fatalf("nested directory not extracted: info=%v err=%v", info, err)
	}
}
