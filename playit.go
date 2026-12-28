package main

// Gerenciador opcional do agente playit.gg (túnel p/ jogadores entrarem
// numa máquina atrás de NAT/container). Correções do log real de
// 2026-12-28: o agente 2.1.1 morreu com "IPC error: Failed to bind to
// socket" porque faltavam ~/.config/playit_gg e um XDG_RUNTIME_DIR
// gravável no container — aqui os dois são criados antes de subir.
//
// Correção 2026-12-28 (v0.2.3): numa máquina com o pacote apt do
// playit instalado, o gerenciador caiu no wrapper do PATH
// (/opt/playit/agent --systemd), que exige systemd e morre em loop no
// container ("IPC socket does not exist yet: /run/playit/playitd.sock").
// Agora o gerenciador SÓ usa binário próprio standalone (validado como
// ELF) na pasta de dados — nunca o wrapper do sistema.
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
	case claim != "":
		// Claim continua válido mesmo se o agente caiu e está no
		// backoff: ele TEM que chegar no heartbeat p/ o botão
		// "Resgatar agente" aparecer no painel sem piscar.
		st.Status, st.ClaimURL = "aguardando_claim", claim
	case running:
		st.Status = "aguardando_tunel"
	}
	return st
}

func playitEnabled() bool {
	v := os.Getenv("NEXANODE_PLAYIT")
	return v == "1" || strings.EqualFold(v, "true")
}

// playitRunDir é onde o pacote apt espera o socket IPC. Criamos se der
// (best-effort), mas o caminho certo é o binário standalone com
// XDG_RUNTIME_DIR próprio — sem depender de /run nem de systemd.
var playitRunDir = "/run/playit"

func playitOwnBinary() string {
	return filepath.Join(dataDir, "playit-agent")
}

// isPlayitSystemWrapper reconhece o wrapper do pacote apt/deb, que só
// funciona com o serviço systemd do playit rodando.
func isPlayitSystemWrapper(path string) bool {
	clean := filepath.Clean(path)
	if strings.HasPrefix(clean, "/opt/playit/") || clean == "/opt/playit" {
		return true
	}
	// /usr/bin/playit e afins do pacote são script/wrapper, não standalone
	for _, d := range []string{"/usr/bin", "/usr/sbin", "/bin", "/sbin"} {
		if filepath.Dir(clean) == d && filepath.Base(clean) == "playit" {
			return true
		}
	}
	return false
}

// isStandaloneBinary: binário oficial é ELF grande; wrapper é script
// pequeno com shebang. Qualquer coisa que não seja ELF é recusada.
func isStandaloneBinary(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return false
	}
	return magic == [4]byte{0x7f, 'E', 'L', 'F'}
}

// ensurePlayitBinary devolve o binário standalone do gerenciador,
// baixando se preciso. NUNCA usa o playit do PATH/pacote apt.
func ensurePlayitBinary(download func(string) error) (string, error) {
	if v := os.Getenv("NEXANODE_PLAYIT_BIN"); v != "" {
		if isPlayitSystemWrapper(v) {
			fmt.Printf("[nexanode] playit: NEXANODE_PLAYIT_BIN=%s é o wrapper do pacote (exige systemd) — ignorando e usando binário próprio\n", v)
		} else {
			return v, nil // caminho explícito do dono da máquina
		}
	}
	own := playitOwnBinary()
	if fi, err := os.Stat(own); err == nil && !fi.IsDir() {
		if isStandaloneBinary(own) {
			return own, nil
		}
		// script/wrapper parado no caminho próprio: quarentena e baixa
		bak := own + ".wrapper-bak"
		os.Remove(bak)
		if err := os.Rename(own, bak); err != nil {
			os.Remove(own)
		}
		fmt.Println("[nexanode] playit: binário próprio não era standalone (wrapper?) — baixando o oficial")
	}
	if err := os.MkdirAll(filepath.Dir(own), 0o755); err != nil {
		return "", err
	}
	fmt.Println("[nexanode] playit: baixando agente oficial standalone…")
	if err := download(own); err != nil {
		return "", err
	}
	if !isStandaloneBinary(own) {
		os.Remove(own)
		return "", fmt.Errorf("download do playit não é binário standalone (ELF)")
	}
	return own, nil
}

// preparePlayitDirs cria HOME/config/runtime próprios na pasta de
// dados (dono = usuário do NexaNode), sem depender do HOME herdado
// (/root no container) nem de /run.
func preparePlayitDirs() (home, runtimeDir string, err error) {
	home = filepath.Join(dataDir, "playit-home")
	runtimeDir = filepath.Join(dataDir, "playit-runtime")
	for _, d := range []struct {
		path string
		perm os.FileMode
	}{
		{filepath.Join(home, ".config", "playit_gg"), 0o755},
		{filepath.Join(home, ".cache"), 0o755},
		{runtimeDir, 0o700},
	} {
		if err := os.MkdirAll(d.path, d.perm); err != nil {
			return "", "", err
		}
		os.Chmod(d.path, d.perm)
	}
	// best-effort: se algum caminho ainda procurar /run/playit
	os.MkdirAll(playitRunDir, 0o755)
	return home, runtimeDir, nil
}

func playitEnv(home, runtimeDir string) []string {
	drop := map[string]bool{"HOME": true, "XDG_RUNTIME_DIR": true,
		"XDG_CONFIG_HOME": true, "XDG_CACHE_HOME": true, "TMPDIR": true}
	env := []string{}
	for _, kv := range os.Environ() {
		if k, _, ok := strings.Cut(kv, "="); ok && drop[k] {
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"HOME="+home,
		"XDG_RUNTIME_DIR="+runtimeDir,
		"XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
		"XDG_CACHE_HOME="+filepath.Join(home, ".cache"),
		"TMPDIR="+runtimeDir,
	)
}

// playitBackoff: 15s, 30s, 60s, 120s, 240s, teto 300s — sem spam de
// restart/log quando o agente cai em loop.
func playitBackoff(failures int) time.Duration {
	if failures < 1 {
		failures = 1
	}
	d := 15 * time.Second << min(failures-1, 5)
	if d > 300*time.Second {
		d = 300 * time.Second
	}
	return d
}

// playitLogSystemdWrapper detecta a assinatura do erro do wrapper apt.
func playitLogSystemdWrapper(text string) bool {
	return strings.Contains(text, "IPC socket does not exist") ||
		strings.Contains(text, "systemctl restart playit") ||
		strings.Contains(text, "/run/playit/playitd.sock")
}

func playitPidIsSystemdWrapper(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return false
	}
	cmd := strings.ReplaceAll(string(b), "\x00", " ")
	return strings.Contains(cmd, "/opt/playit/") || strings.Contains(cmd, "agent --systemd")
}

// runPlayitOnce sobe o agente uma vez e espera ele sair (timeout>0 só
// p/ teste). Devolve quanto tempo ficou vivo.
func runPlayitOnce(bin, home, runtimeDir string, timeout time.Duration) (time.Duration, error) {
	logF, err := os.OpenFile(filepath.Join(dataDir, "playit.log"),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, err
	}
	defer logF.Close()
	cmd := exec.Command(bin)
	cmd.Env = playitEnv(home, runtimeDir)
	cmd.Stdout, cmd.Stderr = logF, logF
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	playitMu.Lock()
	playitCmd = cmd
	playitMu.Unlock()
	os.WriteFile(filepath.Join(dataDir, "playit.pid"),
		[]byte(strconv.Itoa(cmd.Process.Pid)), 0o644)
	if timeout > 0 {
		timer := time.AfterFunc(timeout, func() { cmd.Process.Kill() })
		defer timer.Stop()
	}
	err = cmd.Wait()
	return time.Since(start), err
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

// playitManagerLoop sobe o agente standalone junto do NexaNode quando
// NEXANODE_PLAYIT=1, com pastas próprias, e reinicia com backoff
// exponencial se ele cair. Idempotente: agente vivo pelo pidfile (script
// de setup) não é duplicado — exceto se for o wrapper systemd do pacote
// apt, que é encerrado e substituído pelo standalone.
func playitManagerLoop() {
	if !playitEnabled() {
		return
	}
	failures := 0
	for {
		home, runtimeDir, err := preparePlayitDirs()
		if err != nil {
			fmt.Println("[nexanode] playit: pastas:", err)
			time.Sleep(playitBackoff(failures + 1))
			failures++
			continue
		}
		// resíduo do wrapper apt vivo pelo pidfile: mata e assume
		for _, pf := range []string{filepath.Join(dataDir, "playit.pid"), "/tmp/playit.pid"} {
			if b, err := os.ReadFile(pf); err == nil {
				if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil &&
					pidAlive(pid) && playitPidIsSystemdWrapper(pid) {
					fmt.Printf("[nexanode] playit: encerrando wrapper do pacote apt (PID %d, exige systemd) e usando standalone\n", pid)
					if proc, err := os.FindProcess(pid); err == nil {
						proc.Kill()
					}
					os.Remove(pf)
				}
			}
		}
		if st := playitState(); st.Running {
			failures = 0
			time.Sleep(20 * time.Second)
			continue
		}
		bin, err := ensurePlayitBinary(downloadPlayit)
		if err != nil {
			failures++
			fmt.Printf("[nexanode] playit: %v — nova tentativa em %s\n", err, playitBackoff(failures))
			time.Sleep(playitBackoff(failures))
			continue
		}
		if failures == 0 {
			fmt.Println("[nexanode] playit: subindo agente standalone — claim/endereço no painel")
		}
		ran, err := runPlayitOnce(bin, home, runtimeDir, 0)
		if ran > 2*time.Minute {
			failures = 0
		} else {
			failures++
		}
		wait := playitBackoff(failures)
		hint := ""
		if b, rerr := os.ReadFile(filepath.Join(dataDir, "playit.log")); rerr == nil {
			text := string(b)
			if len(text) > 65536 {
				text = text[len(text)-65536:]
			}
			if playitLogSystemdWrapper(text) {
				hint = " — log indica wrapper systemd do pacote apt; standalone próprio já é o caminho, confira playit.log"
				// binário próprio suspeito: força re-download na próxima
				if bin == playitOwnBinary() {
					os.Rename(bin, bin+".wrapper-bak")
				}
			}
		}
		fmt.Printf("[nexanode] playit: agente caiu após %s (%v), tentativa %d, reiniciando em %s%s\n",
			ran.Round(time.Second), err, failures, wait, hint)
		time.Sleep(wait)
	}
}
