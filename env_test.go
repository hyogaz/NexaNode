package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Regressão do log real (2026-12-28): Terraria rodando como usuário
// nexanode com HOME=/root herdado tentava escrever
// /root/.local/share/Terraria/favorites.json e tomava Permission denied.
// O ambiente do jogo tem que apontar HOME/XDG para dentro do servidor.
func TestServerEnvHomeDentroDoServidor(t *testing.T) {
	t.Setenv("HOME", "/root")
	t.Setenv("XDG_DATA_HOME", "/root/.local/share")
	t.Setenv("XDG_CONFIG_HOME", "/root/.config")
	dir := t.TempDir()
	inst := &Instance{ID: "teste", Dir: dir}
	env := map[string]string{}
	for _, kv := range inst.serverEnv() {
		k, v, _ := strings.Cut(kv, "=")
		if _, dup := env[k]; dup {
			t.Fatalf("variável duplicada no ambiente: %s", k)
		}
		env[k] = v
	}
	home := filepath.Join(dir, ".home")
	want := map[string]string{
		"HOME":            home,
		"XDG_DATA_HOME":   filepath.Join(home, ".local", "share"),
		"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
		"XDG_CACHE_HOME":  filepath.Join(home, ".cache"),
		"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
		"LD_LIBRARY_PATH": dir,
	}
	for k, v := range want {
		if env[k] != v {
			t.Fatalf("%s=%q, esperado %q", k, env[k], v)
		}
		if k != "LD_LIBRARY_PATH" {
			if st, err := os.Stat(v); err != nil || !st.IsDir() {
				t.Fatalf("diretório de %s não criado: %s (%v)", k, v, err)
			}
		}
	}
}

// Start de verdade com binário fake estilo Terraria: escreve
// favorites.json em $HOME/.local/share/Terraria (o caminho do erro real)
// com o agente herdando HOME=/root. Tem que cair dentro do servidor.
func TestStartTerrariaHomeGravavel(t *testing.T) {
	t.Setenv("HOME", "/root")
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		"mkdir -p \"$HOME/.local/share/Terraria\" || exit 9\n" +
		"echo '{}' > \"$HOME/.local/share/Terraria/favorites.json\" || exit 9\n" +
		"echo \"HOME=$HOME\" > env-dump.txt\n" +
		"echo 'Aguardando na porta 25565'\n" +
		"while IFS= read -r line; do case \"$line\" in exit) exit 0;; esac; done\n"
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
	defer inst.stop(true)
	deadline := time.Now().Add(10 * time.Second)
	fav := filepath.Join(dir, ".home", ".local", "share", "Terraria", "favorites.json")
	for {
		if _, err := os.Stat(fav); err == nil {
			break
		}
		if time.Now().After(deadline) {
			b, _ := os.ReadFile(filepath.Join(dir, "env-dump.txt"))
			t.Fatalf("favorites.json não foi criado em %s (env: %s)", fav, b)
		}
		time.Sleep(50 * time.Millisecond)
	}
	b, err := os.ReadFile(filepath.Join(dir, "env-dump.txt"))
	if err != nil || !strings.Contains(string(b), "HOME="+filepath.Join(dir, ".home")) {
		t.Fatalf("HOME do processo errado: %q (%v)", b, err)
	}
	if err := inst.stop(false); err != nil {
		t.Fatalf("stop: %v", err)
	}
}
