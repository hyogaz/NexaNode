package main

import (
	"archive/zip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Ciclo real sem jogo de verdade: binário fake do template Terraria que
// anuncia "Server started", responde ao comando de parada e gera mundo.
// Prova start/online/console/backup-upload/stop/restore do NexaNode.
func TestLifecycleTerrariaFake(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		"mkdir -p Worlds && echo mundo-v1 > Worlds/mundo.wld\n" +
		"echo 'Server started'\n" +
		"while IFS= read -r line; do\n" +
		"  case \"$line\" in\n" +
		"    exit) echo 'salvando e saindo'; exit 0;;\n" +
		"    save) echo 'mundo salvo';;\n" +
		"  esac\n" +
		"done\n"
	if err := os.WriteFile(filepath.Join(dir, "TerrariaServer.bin.x86_64"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	inst := &Instance{ID: "teste", Dir: dir, status: "offline", players: map[string]bool{},
		Payload: Payload{ServerID: "teste", Name: "Fake", Port: 0, RamMb: 512,
			Template: Template{ID: "terraria", Game: "Terraria", Name: "Terraria",
				Runtime: "native", StopCommand: "exit"}}}
	if err := inst.start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		inst.mu.Lock()
		st := inst.status
		inst.mu.Unlock()
		if st == "online" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("não ficou online (status=%s)", st)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := inst.start(); err == nil {
		t.Fatal("segundo start deveria ser recusado")
	}
	// backup com upload p/ painel fake
	var uploaded []byte
	var gotToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken = r.Header.Get("x-backup-token")
		uploaded, _ = io.ReadAll(r.Body)
		w.WriteHeader(200)
	}))
	defer srv.Close()
	oldData := dataDir
	dataDir = t.TempDir()
	defer func() { dataDir = oldData }()
	err := inst.backupCreate(Payload{BackupID: "b1", UploadURL: srv.URL, UploadToken: "tok-teste"})
	if err != nil {
		t.Fatalf("backupCreate: %v", err)
	}
	if gotToken != "tok-teste" || len(uploaded) == 0 {
		t.Fatalf("upload do backup não chegou (token=%q bytes=%d)", gotToken, len(uploaded))
	}
	zr, err := zip.NewReader(strings.NewReader(string(uploaded)), int64(len(uploaded)))
	if err != nil {
		t.Fatalf("backup não é zip: %v", err)
	}
	found := false
	for _, f := range zr.File {
		if f.Name == filepath.Join("Worlds", "mundo.wld") {
			found = true
		}
	}
	if !found {
		t.Fatal("mundo não entrou no backup")
	}
	// parar gracioso pelo comando do template
	if err := inst.stop(false); err != nil {
		t.Fatalf("stop: %v", err)
	}
	inst.mu.Lock()
	st := inst.status
	inst.mu.Unlock()
	if st != "offline" {
		t.Fatalf("depois do stop status=%s", st)
	}
	// restaurar: apaga o mundo, restaura do backup servido pelo painel fake
	os.Remove(filepath.Join(dir, "Worlds", "mundo.wld"))
	dl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(uploaded)
	}))
	defer dl.Close()
	if err := inst.backupRestore(Payload{DownloadURL: dl.URL, DownloadToken: "tok-teste"}); err != nil {
		t.Fatalf("backupRestore: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "Worlds", "mundo.wld"))
	if err != nil || strings.TrimSpace(string(b)) != "mundo-v1" {
		t.Fatalf("mundo restaurado errado: %v %q", err, b)
	}
}

func TestJailSymlinkEscape(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	os.Symlink(outside, filepath.Join(base, "fuga"))
	if _, err := jail(base, "fuga/segredo.txt"); err == nil {
		t.Fatal("jail deveria bloquear symlink para fora")
	}
	if _, err := jail(base, "dentro/ok.txt"); err != nil {
		t.Fatalf("caminho normal recusado: %v", err)
	}
}

func TestUnzipSymlinkNaoEscapa(t *testing.T) {
	dest := t.TempDir()
	outside := t.TempDir()
	zipPath := filepath.Join(t.TempDir(), "evil.zip")
	f, _ := os.Create(zipPath)
	w := zip.NewWriter(f)
	hdr := &zip.FileHeader{Name: "link", Method: zip.Store}
	hdr.SetMode(os.ModeSymlink | 0o777)
	fw, _ := w.CreateHeader(hdr)
	fw.Write([]byte(outside))
	fw2, _ := w.Create("ok.txt")
	fw2.Write([]byte("ok"))
	w.Close()
	f.Close()
	if err := unzipTo(zipPath, dest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dest, "link")); !os.IsNotExist(err) {
		t.Fatal("symlink do zip não deveria ser criado")
	}
	if b, err := os.ReadFile(filepath.Join(dest, "ok.txt")); err != nil || string(b) != "ok" {
		t.Fatalf("arquivo normal do zip falhou: %v", err)
	}
}
