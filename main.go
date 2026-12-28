// NexaNode — agente do NexaHost. Binário único em Go, sem dependências.
// Conecta de saída no painel (funciona atrás de NAT): heartbeat, comandos,
// console, arquivos, backups e métricas. Nenhum comando arbitrário do
// painel é executado: só operações conhecidas de templates declarativos.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// MaxServersPerMachine é o limite duro de servidores por máquina parceira,
// definido pelo Senhor em 2026-12-28. NEXANODE_MAX_SERVERS só pode baixar
// esse teto (máquina fraca), nunca subir acima de 5.
const MaxServersPerMachine = 5

var (
	panelURL  = strings.TrimRight(envOr("NEXAHOST_PANEL", "http://localhost:8080"), "/")
	nodeToken = os.Getenv("NEXANODE_TOKEN")
	dataDir   = envOr("NEXANODE_DATA", "./nexanode-data")
	client    = &http.Client{Timeout: 120 * time.Second}
)

func maxServers() int {
	if v := os.Getenv("NEXANODE_MAX_SERVERS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n < MaxServersPerMachine {
			return n
		}
	}
	return MaxServersPerMachine
}

// checkServerLimit recusa uma instância nova além do limite. Instância já
// conhecida (restart/start do mesmo servidor) nunca é recusada por isto.
func checkServerLimit(serverID string) error {
	instMu.Lock()
	defer instMu.Unlock()
	if _, ok := instances[serverID]; ok {
		return nil
	}
	if len(instances) >= maxServers() {
		return fmt.Errorf("limite de %d servidores por máquina atingido: esta máquina já tem %d servidores. Apague um servidor ou conecte outra máquina parceira", maxServers(), len(instances))
	}
	return nil
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

type Template struct {
	ID           string   `json:"id"`
	Game         string   `json:"game"`
	Name         string   `json:"name"`
	Status       string   `json:"status"`
	Strategy     string   `json:"strategy"`
	Port         int      `json:"port"`
	Protocol     string   `json:"protocol"`
	Runtime      string   `json:"runtime"`
	MinRamMb     int      `json:"minRamMb"`
	StopCommand  string   `json:"stopCommand"`
	Notes        string   `json:"notes"`
	Project      string   `json:"project"`
	Repo         string   `json:"repo"`
	AssetPattern string   `json:"assetPattern"`
	URL          string   `json:"url"`
	SteamApp     int      `json:"steamApp"`
	Addons       []string `json:"addons"`
}

type Payload struct {
	ServerID        string   `json:"serverId"`
	Name            string   `json:"name"`
	Template        Template `json:"template"`
	Version         string   `json:"version"`
	RamMb           int      `json:"ramMb"`
	CPUPercent      int      `json:"cpuPercent"`
	DiskMb          int      `json:"diskMb"`
	MaxPlayers      int      `json:"maxPlayers"`
	WorldSize       int      `json:"worldSize"`       // Terraria: 1=pequeno, 2=médio, 3=grande (autocreate)
	WorldSeed       string   `json:"worldSeed"`       // Terraria: identificador da semente (vazio=aleatória do jogo)
	WorldEvil       int      `json:"worldEvil"`       // Terraria: 0=aleatório, 1=Corrupção, 2=Carmesim
	WorldDifficulty int      `json:"worldDifficulty"` // Terraria: 0=Clássico, 1=Especialista, 2=Mestre, 3=Jornada
	Port            int      `json:"port"`
	Command         string   `json:"command"`
	Path            string   `json:"path"`
	Content         string   `json:"content"`
	From            string   `json:"from"`
	To              string   `json:"to"`
	DataBase64      string   `json:"dataBase64"`
	URL             string   `json:"url"`
	BackupID        string   `json:"backupId"`
	UploadURL       string   `json:"uploadUrl"`
	UploadToken     string   `json:"uploadToken"`
	DownloadURL     string   `json:"downloadUrl"`
	DownloadToken   string   `json:"downloadToken"`
}

type Instance struct {
	ID       string  `json:"id"`
	Dir      string  `json:"dir"`
	Payload  Payload `json:"payload"`
	mu       sync.Mutex
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	status   string
	players  map[string]bool
	lastCPU  uint64
	lastTime time.Time
	diskMb   float64
	diskAt   time.Time
}

var (
	instances = map[string]*Instance{}
	instMu    sync.Mutex
	eventsMu  sync.Mutex
	events    []map[string]any
)

func main() {
	if nodeToken == "" {
		fmt.Println("NEXANODE_TOKEN não definido. Cadastre a máquina no painel (Admin → Máquinas) e use o comando gerado.")
		os.Exit(2)
	}
	os.MkdirAll(filepath.Join(dataDir, "instances"), 0o755)
	loadInstances()
	fmt.Printf("[nexanode] painel %s · dados %s · %s/%s · limite %d servidores/máquina\n", panelURL, dataDir, runtime.GOOS, runtime.GOARCH, maxServers())
	go playitManagerLoop()
	go heartbeatLoop()
	go eventsLoop()
	go metricsLoop()
	commandLoop()
}

// ---------------------------------------------------------------- painel
func panelCall(method, path string, body any) (map[string]any, error) {
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, panelURL+path, rdr)
	req.Header.Set("authorization", "Bearer "+nodeToken)
	req.Header.Set("content-type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("painel %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	var out map[string]any
	json.Unmarshal(data, &out)
	return out, nil
}

func queueEvent(ev map[string]any) {
	eventsMu.Lock()
	events = append(events, ev)
	eventsMu.Unlock()
}
func consoleEvent(id string, lines ...string) {
	queueEvent(map[string]any{"type": "console", "serverId": id, "lines": lines})
}
func statusEvent(id, status string, extra map[string]any) {
	ev := map[string]any{"type": "status", "serverId": id, "status": status}
	for k, v := range extra {
		ev[k] = v
	}
	queueEvent(ev)
}
func eventsLoop() {
	for {
		time.Sleep(800 * time.Millisecond)
		eventsMu.Lock()
		if len(events) == 0 {
			eventsMu.Unlock()
			continue
		}
		batch := events
		events = nil
		eventsMu.Unlock()
		if _, err := panelCall("POST", "/api/node/events", map[string]any{"events": batch}); err != nil {
			eventsMu.Lock()
			events = append(batch, events...)
			eventsMu.Unlock()
			time.Sleep(3 * time.Second)
		}
	}
}
func heartbeatLoop() {
	for {
		ram, disk := hostResources()
		_, err := panelCall("POST", "/api/node/heartbeat", map[string]any{
			"arch": runtime.GOARCH, "cpuCores": runtime.NumCPU(),
			"ramTotalMb": ram, "diskTotalMb": disk,
			"playit": playitState(), "limitsMode": limitsMode(),
			"maxServers": maxServers(), "serverCount": instanceCount(),
		})
		if err != nil {
			fmt.Println("[nexanode] heartbeat:", err)
		}
		time.Sleep(15 * time.Second)
	}
}
func hostResources() (ramMb, diskMb int) {
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "MemTotal:") {
				f := strings.Fields(line)
				if len(f) >= 2 {
					kb, _ := strconv.Atoi(f[1])
					ramMb = kb / 1024
				}
			}
		}
	}
	var st syscall.Statfs_t
	if syscall.Statfs(dataDir, &st) == nil {
		diskMb = int(st.Bavail * uint64(st.Bsize) / 1048576)
	}
	return
}
func playitPresent() bool {
	_, err := exec.LookPath("playit")
	return err == nil || os.Getenv("PLAYIT_SECRET") != ""
}
func limitsMode() string {
	if _, err := exec.LookPath("systemd-run"); err == nil && os.Getenv("NEXANODE_NO_SYSTEMD") == "" {
		return "systemd/cgroups"
	}
	if _, err := exec.LookPath("prlimit"); err == nil {
		return "prlimit (parcial)"
	}
	return "cooperativo (sem cgroups nesta máquina)"
}

// ---------------------------------------------------------------- instâncias
func instanceDir(id string) string { return filepath.Join(dataDir, "instances", id) }
func getInstance(p Payload) *Instance {
	instMu.Lock()
	defer instMu.Unlock()
	if inst, ok := instances[p.ServerID]; ok {
		if p.Template.ID != "" {
			inst.Payload = p
		}
		return inst
	}
	inst := &Instance{ID: p.ServerID, Dir: instanceDir(p.ServerID), Payload: p,
		status: "offline", players: map[string]bool{}}
	os.MkdirAll(inst.Dir, 0o755)
	instances[p.ServerID] = inst
	saveInstances()
	return inst
}
func saveInstances() {
	type saved struct {
		ID      string  `json:"id"`
		Payload Payload `json:"payload"`
	}
	var list []saved
	for _, i := range instances {
		list = append(list, saved{i.ID, i.Payload})
	}
	b, _ := json.Marshal(list)
	os.WriteFile(filepath.Join(dataDir, "instances.json"), b, 0o600)
}
func loadInstances() {
	b, err := os.ReadFile(filepath.Join(dataDir, "instances.json"))
	if err != nil {
		return
	}
	var list []struct {
		ID      string  `json:"id"`
		Payload Payload `json:"payload"`
	}
	if json.Unmarshal(b, &list) != nil {
		return
	}
	for _, s := range list {
		inst := &Instance{ID: s.ID, Dir: instanceDir(s.ID), Payload: s.Payload,
			status: "offline", players: map[string]bool{}}
		// processo órfão de uma execução anterior: encerra para liberar a porta
		if pidB, err := os.ReadFile(filepath.Join(inst.Dir, ".nexa-pid")); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(pidB))); err == nil && pid > 1 {
				if proc, err := os.FindProcess(pid); err == nil {
					if proc.Signal(syscall.Signal(0)) == nil {
						fmt.Printf("[nexanode] encerrando processo órfão %d da instância %s\n", pid, s.ID)
						proc.Signal(syscall.SIGTERM)
					}
				}
			}
			os.Remove(filepath.Join(inst.Dir, ".nexa-pid"))
		}
		instances[s.ID] = inst
	}
}

// ---------------------------------------------------------------- comandos
type Command struct {
	ID       string  `json:"id"`
	Type     string  `json:"type"`
	ServerID string  `json:"serverId"`
	Payload  Payload `json:"payload"`
}

func commandLoop() {
	for {
		out, err := panelCall("GET", "/api/node/commands", nil)
		if err != nil {
			fmt.Println("[nexanode] comandos:", err)
			time.Sleep(5 * time.Second)
			continue
		}
		raw, _ := json.Marshal(out["commands"])
		var cmds []Command
		json.Unmarshal(raw, &cmds)
		for _, c := range cmds {
			go runCommand(c)
		}
		time.Sleep(1200 * time.Millisecond)
	}
}
func runCommand(c Command) {
	result, err := execute(c)
	body := map[string]any{"ok": err == nil, "result": result}
	if err != nil {
		body["error"] = err.Error()
	}
	panelCall("POST", "/api/node/commands/"+c.ID+"/result", body)
}
func instanceCount() int {
	instMu.Lock()
	defer instMu.Unlock()
	return len(instances)
}

func execute(c Command) (map[string]any, error) {
	p := c.Payload
	if p.ServerID == "" {
		p.ServerID = c.ServerID
	}
	// Limite de 5 imposto também na máquina (defesa em profundidade: vale
	// mesmo se o painel mandar um 6º servidor por engano).
	if c.Type == "install" || c.Type == "start" || c.Type == "restart" {
		if err := checkServerLimit(p.ServerID); err != nil {
			statusEvent(p.ServerID, "erro", map[string]any{"error": err.Error()})
			return nil, err
		}
	}
	inst := getInstance(p)
	switch c.Type {
	case "install":
		return nil, inst.install()
	case "start":
		return nil, inst.start()
	case "stop":
		return nil, inst.stop(false)
	case "kill":
		return nil, inst.stop(true)
	case "restart":
		inst.stop(false)
		time.Sleep(500 * time.Millisecond)
		return nil, inst.start()
	case "delete":
		inst.stop(true)
		instMu.Lock()
		delete(instances, inst.ID)
		instMu.Unlock()
		saveInstances()
		return nil, os.RemoveAll(inst.Dir)
	case "console":
		return nil, inst.sendCommand(p.Command)
	case "players":
		return inst.queryPlayers()
	case "backup_create":
		return nil, inst.backupCreate(p)
	case "backup_restore":
		return nil, inst.backupRestore(p)
	case "download_file":
		return nil, inst.downloadTo(p.URL, p.Path)
	default:
		if strings.HasPrefix(c.Type, "file_") {
			return inst.fileOp(strings.TrimPrefix(c.Type, "file_"), p)
		}
		return nil, fmt.Errorf("comando desconhecido: %s", c.Type)
	}
}
