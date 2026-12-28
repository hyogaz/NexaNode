package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestJail(t *testing.T) {
	base := t.TempDir()
	if _, err := jail(base, "../fora.txt"); err == nil {
		t.Fatal("jail deveria bloquear ../")
	}
	if _, err := jail(base, "world/level.dat"); err != nil {
		t.Fatalf("caminho válido recusado: %v", err)
	}
	if _, err := jail(base, "/etc/passwd"); err != nil {
		// caminho absoluto é tratado como relativo à instância
		t.Fatalf("absoluto deveria cair dentro da jail: %v", err)
	}
}

func TestVersionLess(t *testing.T) {
	if !versionLess("1.21.4", "1.21.11") {
		t.Fatal("1.21.4 < 1.21.11")
	}
	if versionLess("26.1", "1.21.11") {
		t.Fatal("26.1 > 1.21.11")
	}
}

func TestZipRoundtrip(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "world"), 0o755)
	os.WriteFile(filepath.Join(dir, "world", "level.dat"), []byte("mundo"), 0o644)
	zipPath := filepath.Join(dir, "backup.zip")
	if err := zipPathFn(filepath.Join(dir, "world"), zipPath, dir); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "restaurado")
	if err := unzipTo(zipPath, out); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(out, "world", "level.dat"))
	if err != nil || string(b) != "mundo" {
		t.Fatalf("restore falhou: %v %q", err, b)
	}
}
