package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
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
