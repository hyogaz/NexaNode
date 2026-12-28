package main

// Gerenciador opcional do agente playit.gg (túnel p/ jogadores entrarem
// numa máquina atrás de NAT/container). Correções do log real de
// 2026-12-28: o agente 2.1.1 morreu com "IPC error: Failed to bind to
// socket" porque faltavam ~/.config/playit_gg e um XDG_RUNTIME_DIR
// gravável no container — aqui os dois são criados antes de subir.
//
// Segurança: o secret do agente (playit.toml) NUNCA é lido nem enviado
// ao painel. Só reportamos estado, claim URL e endereço público do
// túnel extraídos do log. Sem endereço no log = "aguardando túnel",
// nenhum endereço é inventado.

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type PlayitState struct {
	Running  bool   `json:"running"`
	Status   string `json:"status"` // desligado|aguardando_claim|aguardando_tunel|tunel_ativo
	ClaimURL string `json:"claimUrl,omitempty"`
	Address  string `json:"address,omitempty"`
}

var (
	playitClaimRe   = regexp.MustCompile(`https://playit\.gg/claim/[A-Za-z0-9-]+`)
	playitAddressRe = regexp.MustCompile(`(?i)\b([a-z0-9][a-z0-9-]*\.(?:[a-z0-9-]+\.)*(?:ply\.gg|joinmc\.link))(?::([0-9]{2,5}))?\b`)
)

// parsePlayitLog extrai claim URL e endereço público do log do agente.
// Endereço presente = túnel ativo e claim já resgatado (claim some).
func parsePlayitLog(text string) (claimURL, address string) {
	if m := playitClaimRe.FindAllString(text, -1); len(m) > 0 {
		claimURL = m[len(m)-1]
	}
	if m := playitAddressRe.FindAllStringSubmatch(text, -1); len(m) > 0 {
		last := m[len(m)-1]
		address = strings.ToLower(last[1])
		if last[2] != "" {
			address += ":" + last[2]
		}
		claimURL = ""
	}
	return
}

func playitLogPath() string {
	if v := os.Getenv("NEXANODE_PLAYIT_LOG"); v != "" {
		return v
	}
	// log do gerenciador interno; o script de setup usa /tmp/playit.log
	if _, err := os.Stat(filepath.Join(dataDir, "playit.log")); err == nil {
		return filepath.Join(dataDir, "playit.log")
	}
	return "/tmp/playit.log"
}

func pidAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	proc, err := os.FindProcess(pid)
	return err == nil && proc.Signal(syscall.Signal(0)) == nil
}

var (
	playitMu  sync.Mutex
	playitCmd *exec.Cmd
)

// playitState lê pidfile/log (do gerenciador interno ou do script de
// setup) e monta o estado p/ heartbeat. Não lê playit.toml.
func playitState() PlayitState {
	st := PlayitState{Status: "desligado"}
	running := false
	playitMu.Lock()
	if playitCmd != nil && playitCmd.Process != nil && pidAlive(playitCmd.Process.Pid) {
		running = true
	}
	playitMu.Unlock()
	if !running {
		for _, pf := range []string{filepath.Join(dataDir, "playit.pid"), "/tmp/playit.pid"} {
			if b, err := os.ReadFile(pf); err == nil {
				if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pidAlive(pid) {
					running = true
					break
				}
			}
		}
	}
	claim, address := "", ""
	if b, err := os.ReadFile(playitLogPath()); err == nil {
		text := string(b)
		if len(text) > 262144 {
			text = text[len(text)-262144:]
		}
		claim, address = parsePlayitLog(text)
	}
	st.Running = running
	switch {
	case address != "" && running:
		st.Status, st.Address = "tunel_ativo", address
	case claim != "" && running:
		st.Status, st.ClaimURL = "aguardando_claim", claim
	case running:
		st.Status = "aguardando_tunel"
		st.Address = address // pode vir vazio; nunca inventado
	}
	return st
}

func playitEnabled() bool {
	v := os.Getenv("NEXANODE_PLAYIT")
	return v == "1" || strings.EqualFold(v, "true")
}

func playitBinary() string {
	if v := os.Getenv("NEXANODE_PLAYIT_BIN"); v != "" {
		return v
	}
	candidates := []string{filepath.Join(dataDir, "playit")}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".local", "bin", "playit"))
	}
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			return c
		}
	}
	if p, err := exec.LookPath("playit"); err == nil {
		return p
	}
	return filepath.Join(dataDir, "playit")
}

func downloadPlayit(dst string) error {
	assets := map[string][]string{
		"amd64": {"playit-linux-amd64"},
		"arm64": {"playit-linux-aarch64", "playit-linux-arm64"},
	}
	names, ok := assets[runtime.GOARCH]
	if !ok {
		return fmt.Errorf("playit sem binário oficial para %s", runtime.GOARCH)
	}
	var lastErr error
	for _, name := range names {
		url := "https://github.com/playit-cloud/playit-agent/releases/latest/download/" + name
		resp, err := http.Get(url) //nolint:bodyclose
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode != 200 {
			resp.Body.Close()
			lastErr = fmt.Errorf("download playit %s: HTTP %d", name, resp.StatusCode)
			continue
		}
		tmp := dst + ".tmp"
		f, err := os.Create(tmp)
		if err != nil {
			resp.Body.Close()
			return err
		}
		_, err = io.Copy(f, resp.Body)
		resp.Body.Close()
		f.Close()
		if err != nil {
			os.Remove(tmp)
			return err
		}
		os.Chmod(tmp, 0o755)
		return os.Rename(tmp, dst)
	}
	return lastErr
}

// playitManagerLoop sobe o agente junto do NexaNode quando
// NEXANODE_PLAYIT=1, com as pastas que faltavam no container, e
// reinicia com espera se ele cair. Idempotente: se já há agente vivo
// pelo pidfile (script de setup), não sobe outro.
func playitManagerLoop() {
	if !playitEnabled() {
		return
	}
	home, _ := os.UserHomeDir()
	if home == "" {
		home = dataDir
	}
	runtimeDir := filepath.Join(dataDir, "playit-runtime")
	os.MkdirAll(filepath.Join(home, ".config", "playit_gg"), 0o755)
	os.MkdirAll(runtimeDir, 0o700)
	bin := playitBinary()
	for {
		if st := playitState(); st.Running {
			time.Sleep(20 * time.Second)
			continue
		}
		if _, err := os.Stat(bin); err != nil {
			fmt.Println("[nexanode] playit: baixando agente oficial…")
			if err := downloadPlayit(bin); err != nil {
				fmt.Println("[nexanode] playit: download falhou:", err)
				time.Sleep(60 * time.Second)
				continue
			}
		}
		logF, err := os.OpenFile(filepath.Join(dataDir, "playit.log"),
			os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Println("[nexanode] playit: log:", err)
			time.Sleep(30 * time.Second)
			continue
		}
		cmd := exec.Command(bin)
		cmd.Env = append(os.Environ(),
			"HOME="+home,
			"XDG_RUNTIME_DIR="+runtimeDir,
			"XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
		)
		cmd.Stdout, cmd.Stderr = logF, logF
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			fmt.Println("[nexanode] playit: start falhou:", err)
			logF.Close()
			time.Sleep(30 * time.Second)
			continue
		}
		playitMu.Lock()
		playitCmd = cmd
		playitMu.Unlock()
		os.WriteFile(filepath.Join(dataDir, "playit.pid"),
			[]byte(strconv.Itoa(cmd.Process.Pid)), 0o644)
		fmt.Printf("[nexanode] playit: agente rodando (PID %d) — claim/endereço no painel\n", cmd.Process.Pid)
		cmd.Wait()
		logF.Close()
		fmt.Println("[nexanode] playit: agente caiu, reiniciando em 15s (veja playit.log)")
		time.Sleep(15 * time.Second)
	}
}
