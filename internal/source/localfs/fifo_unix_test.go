//go:build !windows

package localfs

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestRejectsFIFO(t *testing.T) {
	root := t.TempDir()
	name := filepath.Join(root, "pipe.yml")
	if err := syscall.Mkfifo(name, 0o600); err != nil {
		t.Fatal(err)
	}
	source, err := New(map[string]string{"": root})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := source.Open(context.Background(), "", "pipe.yml"); err == nil {
		t.Fatal("FIFO opened as a template")
	}
}

func TestScanContinuesAfterFileError(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "good.yml"), "good")
	if err := syscall.Mkfifo(filepath.Join(root, "broken.yml"), 0o600); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "ignored.txt"), "ignored")

	files, err := Scan(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].Err != nil || string(files[0].Data) != "good" || files[1].Err == nil {
		t.Fatalf("Scan() = %#v, want good.yml followed by an errored broken.yml", files)
	}
}

func TestScanContinuesAfterUnreadableFile(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "good.yml"), "good")
	bad := filepath.Join(root, "unreadable.yml")
	write(t, bad, "secret")
	if err := os.Chmod(bad, 0); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(bad, 0o600) }()

	files, err := Scan(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].Err != nil || string(files[0].Data) != "good" {
		t.Fatalf("Scan() = %#v, want good.yml to remain readable", files)
	}
	if files[1].Err == nil {
		t.Skip("filesystem permissions do not prevent reads for this test process")
	}
}
