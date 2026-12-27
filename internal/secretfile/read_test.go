package secretfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBoundedCredentials(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "token")
	if err := os.WriteFile(path, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	mount := filepath.Join(dir, "mount")
	if err := os.Symlink(path, mount); err != nil {
		t.Fatal(err)
	}
	if data, err := Read(mount, 4); err != nil || string(data) != "test" {
		t.Fatalf("mounted token: %v", err)
	}
	if data, err := Read(path, 3); err == nil || data != nil {
		t.Fatal("returned oversized data")
	}
	if _, err := Read(dir, 4); err == nil {
		t.Fatal("accepted directory")
	}
	if _, err := Read(path+".missing", 4); !os.IsNotExist(err) {
		t.Fatal("missing file status lost")
	}
}
