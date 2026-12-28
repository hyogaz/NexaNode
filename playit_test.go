package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const logClaimFake = `2026-12-28T22:18:38Z INFO playitd::daemon: Starting playitd version=2.1.1
Visit https://playit.gg/claim/abc123XYZ to claim this agent
secret_key = "NAO-PODE-VAZAR"
`

const logTunelFake = `INFO playitd: agent claimed and connected
INFO tunnel ready: terraria-nexa.gl.at.ply.gg:25565 -> 127.0.0.1:25565
INFO minecraft: algo.gl.joinmc.link
`

func TestParsePlayitLogClaim(t *testing.T) {
	claim, addr := parsePlayitLog(logClaimFake)
	if claim != "https://playit.gg/claim/abc123XYZ" {
		t.Fatalf("claim = %q", claim)
	}
	if addr != "" {
		t.Fatalf("endereço inventado: %q", addr)
	}
}

func TestParsePlayitLogEndereco(t *testing.T) {
	claim, addr := parsePlayitLog(logClaimFake + logTunelFake)
	if addr != "algo.gl.joinmc.link" {
		t.Fatalf("endereço = %q", addr)
	}
	if claim != "" {
		t.Fatalf("claim deveria sumir com túnel ativo: %q", claim)
	}
	_, addr = parsePlayitLog("tunnel: terraria-nexa.gl.at.ply.gg:25565\n")
	if addr != "terraria-nexa.gl.at.ply.gg:25565" {
		t.Fatalf("endereço ply.gg = %q", addr)
	}
}

func TestPlayitStateHeartbeatSemSecret(t *testing.T) {
	dir := t.TempDir()
	oldData, oldLog := dataDir, os.Getenv("NEXANODE_PLAYIT_LOG")
	dataDir = dir
	defer func() { dataDir = oldData; os.Setenv("NEXANODE_PLAYIT_LOG", oldLog) }()
	logPath := filepath.Join(dir, "playit.log")
	os.WriteFile(logPath, []byte(logClaimFake), 0o644)
	os.Setenv("NEXANODE_PLAYIT_LOG", logPath)
	// pidfile apontando p/ este processo = agente "vivo" no teste
	os.WriteFile(filepath.Join(dir, "playit.pid"), []byte(strconv.Itoa(os.Getpid())), 0o644)

	st := playitState()
	if !st.Running || st.Status != "aguardando_claim" || st.ClaimURL == "" {
		t.Fatalf("estado inesperado: %+v", st)
	}
	b, _ := json.Marshal(map[string]any{"playit": st})
	if strings.Contains(string(b), "NAO-PODE-VAZAR") || strings.Contains(string(b), "secret") ||
		strings.Contains(string(b), "playit.toml") {
		t.Fatalf("heartbeat vazou secret: %s", b)
	}
	t.Logf("heartbeat playit: %s", b)

	// túnel ativo
	os.WriteFile(logPath, []byte(logTunelFake), 0o644)
	st = playitState()
	if st.Status != "tunel_ativo" || st.Address == "" {
		t.Fatalf("túnel ativo esperado: %+v", st)
	}
	// agente morto: nada de endereço/claim fingido
	os.WriteFile(filepath.Join(dir, "playit.pid"), []byte("999999"), 0o644)
	st = playitState()
	if st.Running || st.Status != "desligado" || st.Address != "" {
		t.Fatalf("agente morto deveria ser desligado sem endereço: %+v", st)
	}
}

func writeELF(t *testing.T, path string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, append([]byte{0x7f, 'E', 'L', 'F'}, make([]byte, 1024)...), 0o755)
}

func TestEnsurePlayitBinaryIgnoraWrapperApt(t *testing.T) {
	dir := t.TempDir()
	oldData := dataDir
	dataDir = dir
	defer func() { dataDir = oldData }()
	// máquina do Senhor: pacote apt instalado, wrapper no PATH/env
	t.Setenv("NEXANODE_PLAYIT_BIN", "/opt/playit/agent")
	downloaded := false
	bin, err := ensurePlayitBinary(func(dst string) error {
		downloaded = true
		writeELF(t, dst)
		return nil
	})
	if err != nil || !downloaded || bin != filepath.Join(dir, "playit-agent") {
		t.Fatalf("bin=%q downloaded=%v err=%v", bin, downloaded, err)
	}
	// segunda vez: standalone próprio válido, sem baixar de novo
	t.Setenv("NEXANODE_PLAYIT_BIN", "")
	bin, err = ensurePlayitBinary(func(string) error { t.Fatal("não devia baixar"); return nil })
	if err != nil || bin != filepath.Join(dir, "playit-agent") {
		t.Fatalf("reuso: bin=%q err=%v", bin, err)
	}
}

func TestEnsurePlayitBinaryQuarentenaWrapper(t *testing.T) {
	dir := t.TempDir()
	oldData := dataDir
	dataDir = dir
	defer func() { dataDir = oldData }()
	t.Setenv("NEXANODE_PLAYIT_BIN", "")
	// script wrapper parado no caminho próprio (shebang, não ELF)
	os.WriteFile(filepath.Join(dir, "playit-agent"),
		[]byte("#!/bin/sh\nexec /opt/playit/agent --systemd\n"), 0o755)
	bin, err := ensurePlayitBinary(func(dst string) error { writeELF(t, dst); return nil })
	if err != nil || !isStandaloneBinary(bin) {
		t.Fatalf("bin=%q err=%v", bin, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "playit-agent.wrapper-bak")); err != nil {
		t.Fatalf("wrapper não foi pra quarentena: %v", err)
	}
	for _, p := range []string{"/opt/playit/agent", "/opt/playit/playit", "/usr/bin/playit"} {
		if !isPlayitSystemWrapper(p) {
			t.Fatalf("%s deveria ser wrapper do sistema", p)
		}
	}
}

func TestPreparePlayitDirsEEnv(t *testing.T) {
	dir := t.TempDir()
	oldData, oldRun := dataDir, playitRunDir
	dataDir, playitRunDir = dir, filepath.Join(dir, "run-playit")
	defer func() { dataDir, playitRunDir = oldData, oldRun }()
	t.Setenv("HOME", "/root") // herdado do container, como no log dele
	home, runtimeDir, err := preparePlayitDirs()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Join(home, ".config", "playit_gg"), runtimeDir, playitRunDir} {
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
			t.Fatalf("pasta %s não criada: %v", d, err)
		}
	}
	env := playitEnv(home, runtimeDir)
	seen := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if _, dup := seen[k]; dup && (k == "HOME" || k == "XDG_RUNTIME_DIR") {
			t.Fatalf("env duplicado: %s", k)
		}
		seen[k] = v
	}
	if seen["HOME"] != home || seen["XDG_RUNTIME_DIR"] != runtimeDir {
		t.Fatalf("env errado: HOME=%q XDG_RUNTIME_DIR=%q", seen["HOME"], seen["XDG_RUNTIME_DIR"])
	}
}

func TestPlayitBackoff(t *testing.T) {
	want := []int{15, 30, 60, 120, 240, 300, 300}
	for i, w := range want {
		if got := int(playitBackoff(i + 1).Seconds()); got != w {
			t.Fatalf("backoff(%d)=%ds, quer %ds", i+1, got, w)
		}
	}
}

// Fake que simula EXATAMENTE o erro do log do Senhor + caminho corrigido.
func TestPlayitFakeWrapperECorrigido(t *testing.T) {
	dir := t.TempDir()
	oldData, oldRun := dataDir, playitRunDir
	dataDir, playitRunDir = dir, filepath.Join(dir, "run-playit")
	defer func() { dataDir, playitRunDir = oldData, oldRun }()
	home, runtimeDir, err := preparePlayitDirs()
	if err != nil {
		t.Fatal(err)
	}
	// 1) wrapper apt: morre com a assinatura do erro real
	wrapper := filepath.Join(dir, "fake-wrapper")
	os.WriteFile(wrapper, []byte("#!/bin/sh\necho 'The playit service is running, but its IPC socket does not exist yet:'\necho '  /run/playit/playitd.sock'\necho 'Restart the service, then try again:'\necho '  sudo systemctl restart playit'\nexit 1\n"), 0o755)
	if _, err := runPlayitOnce(wrapper, home, runtimeDir, 5*time.Second); err == nil {
		t.Fatal("wrapper deveria morrer")
	}
	logB, _ := os.ReadFile(filepath.Join(dir, "playit.log"))
	if !playitLogSystemdWrapper(string(logB)) {
		t.Fatalf("assinatura do erro não detectada:\n%s", logB)
	}
	// 2) caminho corrigido: standalone imprime claim e fica vivo;
	// claim chega no heartbeat mesmo após o processo sair (backoff)
	fixed := filepath.Join(dir, "fake-standalone")
	os.WriteFile(fixed, []byte("#!/bin/sh\necho 'Visit https://playit.gg/claim/abc123XYZ to claim this agent'\nsleep 30\n"), 0o755)
	ran, _ := runPlayitOnce(fixed, home, runtimeDir, 1500*time.Millisecond)
	if ran < time.Second {
		t.Fatalf("standalone corrigido morreu cedo: %s", ran)
	}
	os.Setenv("NEXANODE_PLAYIT_LOG", filepath.Join(dir, "playit.log"))
	defer os.Unsetenv("NEXANODE_PLAYIT_LOG")
	st := playitState() // processo já morto pelo timeout = janela de backoff
	if st.Status != "aguardando_claim" || st.ClaimURL != "https://playit.gg/claim/abc123XYZ" {
		t.Fatalf("claim não chegou no heartbeat: %+v", st)
	}
	b, _ := json.Marshal(map[string]any{"playit": st})
	t.Logf("heartbeat playit (backoff): %s", b)
}
