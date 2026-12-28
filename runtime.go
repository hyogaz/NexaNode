package main

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ---------------------------------------------------------------- processo
func (inst *Instance) startCommand() ([]string, error) {
	p := inst.Payload
	t := p.Template
	ram := p.RamMb
	if ram <= 0 {
		ram = t.MinRamMb
	}
	switch t.Runtime {
	case "java21", "java17":
		java, err := inst.ensureJava()
		if err != nil {
			return nil, err
		}
		// Forge/NeoForge geram run.sh / args file
		if _, err := os.Stat(filepath.Join(inst.Dir, "run.sh")); err == nil &&
			(t.ID == "forge" || t.ID == "neoforge") {
			os.WriteFile(filepath.Join(inst.Dir, "user_jvm_args.txt"),
				[]byte(fmt.Sprintf("-Xms512M\n-Xmx%dM\n", ram)), 0o644)
			return []string{"bash", "run.sh", "nogui"}, nil
		}
		jar := "server.jar"
		if _, err := os.Stat(filepath.Join(inst.Dir, jar)); err != nil {
			entries, _ := os.ReadDir(inst.Dir)
			for _, e := range entries {
				if strings.HasSuffix(e.Name(), ".jar") && !strings.Contains(e.Name(), "installer") {
					jar = e.Name()
					break
				}
			}
		}
		args := []string{java, "-Xms512M", fmt.Sprintf("-Xmx%dM", ram),
			"-XX:+UseG1GC", "-Dfile.encoding=UTF-8"}
		args = append(args, javaProxyArgs()...)
		args = append(args, "-jar", jar)
		if t.Game == "Minecraft Java" || t.ID == "mindustry" {
			args = append(args, "nogui")
		}
		return args, nil
	case "php":
		php, err := exec.LookPath("php")
		if err != nil {
			return nil, fmt.Errorf("PHP não encontrado nesta máquina (PocketMine exige PHP 8.2+ com extensões)")
		}
		return []string{php, "PocketMine-MP.phar", "--no-wizard"}, nil
	case "dotnet":
		dotnet, err := exec.LookPath("dotnet")
		if err != nil {
			return nil, fmt.Errorf(".NET não encontrado nesta máquina (instale o runtime .NET 8)")
		}
		if t.ID == "tmodloader" {
			return []string{dotnet, "tModLoader.dll", "-server", "-config", "serverconfig.txt",
				"-port", strconv.Itoa(p.Port), "-maxplayers", strconv.Itoa(p.MaxPlayers)}, nil
		}
		if t.ID == "tshock" {
			return []string{dotnet, "TShock.Server.dll", "-port", strconv.Itoa(p.Port),
				"-maxplayers", strconv.Itoa(p.MaxPlayers)}, nil
		}
		return nil, fmt.Errorf("runtime dotnet sem comando para %s", t.ID)
	default: // native / steamcmd
		switch t.ID {
		case "terraria":
			return []string{"./TerrariaServer.bin.x86_64", "-config", "serverconfig.txt"}, nil
		case "bedrock":
			return []string{"./bedrock_server"}, nil
		case "openttd":
			return []string{"./openttd", "-D", "-x", "-c", "openttd.cfg"}, nil
		case "luanti":
			for _, bin := range []string{"./bin/luantiserver", "./luantiserver", "./bin/minetestserver"} {
				if _, err := os.Stat(filepath.Join(inst.Dir, bin)); err == nil {
					return []string{bin, "--port", strconv.Itoa(p.Port)}, nil
				}
			}
			return nil, fmt.Errorf("binário do servidor Luanti não encontrado (a release pode não trazer servidor headless para esta plataforma)")
		case "factorio":
			return []string{"./bin/x64/factorio", "--start-server", "saves/nexahost.zip",
				"--port", strconv.Itoa(p.Port), "--server-settings", "server-settings.json"}, nil
		case "dst":
			bin := "./bin64/dontstarve_dedicated_server_nullrenderer_x64"
			if _, err := os.Stat(filepath.Join(inst.Dir, bin)); err != nil {
				bin = "./bin/dontstarve_dedicated_server_nullrenderer"
			}
			return []string{bin, "-console", "-cluster", "nexahost", "-shard", "Master"}, nil
		case "zomboid":
			return []string{"./start-server.sh", "-servername", "nexahost"}, nil
		case "stardew":
			return nil, fmt.Errorf("Stardew Valley não tem servidor dedicado oficial: envie seus arquivos do jogo + SMAPI e ajuste o comando com o administrador")
		}
		return nil, fmt.Errorf("sem comando de início para %s", t.ID)
	}
}

// serverEnv monta o ambiente do processo do jogo (e dos instaladores):
// HOME e XDG_* apontam para dentro da pasta do servidor (.home), nunca
// herdados do agente — o NexaNode pode rodar como usuário nexanode com
// HOME=/root herdado do instalador/container, e jogos como o Terraria
// tentavam escrever em /root/.local/share/Terraria (Permission denied).
// Os diretórios são criados pelo próprio agente, logo com o dono certo
// (o mesmo usuário que roda o jogo). Cada servidor tem seu .home, então
// favorites/config de um não vazam para outro e entram no backup.
func (inst *Instance) serverEnv() []string {
	home := filepath.Join(inst.Dir, ".home")
	xdgData := filepath.Join(home, ".local", "share")
	xdgConfig := filepath.Join(home, ".config")
	xdgCache := filepath.Join(home, ".cache")
	xdgState := filepath.Join(home, ".local", "state")
	for _, d := range []string{home, xdgData, xdgConfig, xdgCache, xdgState} {
		os.MkdirAll(d, 0o755)
	}
	overrides := map[string]string{
		"HOME":            home,
		"XDG_DATA_HOME":   xdgData,
		"XDG_CONFIG_HOME": xdgConfig,
		"XDG_CACHE_HOME":  xdgCache,
		"XDG_STATE_HOME":  xdgState,
		"LD_LIBRARY_PATH": inst.Dir,
	}
	env := make([]string, 0, len(os.Environ())+len(overrides))
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if _, replaced := overrides[key]; !replaced {
			env = append(env, kv)
		}
	}
	for _, key := range []string{"HOME", "XDG_DATA_HOME", "XDG_CONFIG_HOME",
		"XDG_CACHE_HOME", "XDG_STATE_HOME", "LD_LIBRARY_PATH"} {
		env = append(env, key+"="+overrides[key])
	}
	return env
}

func (inst *Instance) start() error {
	inst.mu.Lock()
	defer inst.mu.Unlock()
	if inst.cmd != nil && inst.cmd.Process != nil {
		return fmt.Errorf("servidor já está %s", inst.status)
	}
	// porta livre?
	if inst.Payload.Port > 0 && inst.Payload.Template.Protocol != "udp" {
		ln, err := net.Listen("tcp", fmt.Sprintf(":%d", inst.Payload.Port))
		if err != nil {
			return fmt.Errorf("porta %d ocupada nesta máquina", inst.Payload.Port)
		}
		ln.Close()
	}
	// Terraria: aplica o tamanho de mundo escolhido antes de subir (só
	// mexe na linha autocreate; mundo existente nunca é apagado).
	if inst.Payload.Template.Game == "Terraria" {
		inst.syncTerrariaConfig()
	}
	args, err := inst.startCommand()
	if err != nil {
		statusEvent(inst.ID, "erro", map[string]any{"error": err.Error()})
		return err
	}
	// limites: systemd-run quando disponível
	full := args
	if strings.HasPrefix(limitsMode(), "systemd") {
		ram := inst.Payload.RamMb
		if ram <= 0 {
			ram = 1024
		}
		cpu := inst.Payload.CPUPercent
		if cpu <= 0 {
			cpu = 100
		}
		full = append([]string{"systemd-run", "--user", "--scope", "--quiet",
			"-p", fmt.Sprintf("MemoryMax=%dM", ram+512),
			"-p", fmt.Sprintf("CPUQuota=%d%%", cpu), "--"}, args...)
	}
	startOnce := func(argv []string) (*exec.Cmd, io.WriteCloser, io.ReadCloser, chan error, error) {
		c := exec.Command(argv[0], argv[1:]...)
		// grupo próprio: kill/stop forçado derruba filhos (bash run.sh, java filho)
		c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		c.Dir = inst.Dir
		c.Env = inst.serverEnv()
		stdin, err := c.StdinPipe()
		if err != nil {
			return nil, nil, nil, nil, err
		}
		pr, pw, err := os.Pipe()
		if err != nil {
			return nil, nil, nil, nil, err
		}
		c.Stdout = pw
		c.Stderr = pw
		if err := c.Start(); err != nil {
			pr.Close()
			pw.Close()
			return nil, nil, nil, nil, err
		}
		pw.Close() // o filho segura a ponta de escrita; EOF chega quando ele sai
		exitCh := make(chan error, 1)
		go func() { exitCh <- c.Wait() }()
		return c, stdin, pr, exitCh, nil
	}
	cmd, stdin, stdout, exitCh, err := startOnce(full)
	if err == nil && full[0] == "systemd-run" {
		// systemd-run pode "iniciar" e morrer logo depois (sem bus em
		// container/host gratuito): janela de graça e reserva direta.
		select {
		case <-exitCh:
			inst.log("systemd-run indisponível aqui; iniciando sem cgroups (limite cooperativo).")
			stdout.Close()
			cmd, stdin, stdout, exitCh, err = startOnce(args)
		case <-time.After(600 * time.Millisecond):
		}
	} else if err != nil && full[0] == "systemd-run" {
		inst.log("systemd-run indisponível aqui; iniciando sem cgroups (limite cooperativo).")
		cmd, stdin, stdout, exitCh, err = startOnce(args)
	}
	if err != nil {
		statusEvent(inst.ID, "erro", map[string]any{"error": err.Error()})
		return err
	}
	inst.cmd = cmd
	inst.stdin = stdin
	inst.status = "iniciando"
	inst.players = map[string]bool{}
	os.WriteFile(filepath.Join(inst.Dir, ".nexa-pid"), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
	statusEvent(inst.ID, "iniciando", map[string]any{"error": ""})
	inst.log("Iniciando %s na porta %d/%s…", inst.Payload.Template.Name, inst.Payload.Port, inst.Payload.Template.Protocol)
	go inst.readConsole(stdout)
	go func() {
		err := <-exitCh
		inst.mu.Lock()
		wasOnline := inst.status
		inst.cmd = nil
		inst.stdin = nil
		inst.status = "offline"
		inst.players = map[string]bool{}
		inst.mu.Unlock()
		os.Remove(filepath.Join(inst.Dir, ".nexa-pid"))
		if wasOnline != "parando" && err != nil {
			inst.log("O servidor encerrou: %v", err)
			statusEvent(inst.ID, "erro", map[string]any{"error": err.Error()})
		} else {
			statusEvent(inst.ID, "offline", nil)
		}
	}()
	return nil
}

var (
	reJoin  = regexp.MustCompile(`([A-Za-z0-9_]{3,16}) joined the game`)
	reLeave = regexp.MustCompile(`([A-Za-z0-9_]{3,16}) left the game`)
	reDone  = regexp.MustCompile(`Done \(|Server started|Listening on|World loaded|Starting server|server is ready|Type .help. for a list of commands|Aguardando na porta|Servidor inicializado|Listening on port`)
)

func (inst *Instance) readConsole(r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	var batch []string
	var batchMu sync.Mutex
	flush := func() {
		batchMu.Lock()
		defer batchMu.Unlock()
		if len(batch) > 0 {
			consoleEvent(inst.ID, batch...)
			batch = nil
		}
	}
	done := make(chan struct{})
	ticker := time.NewTicker(700 * time.Millisecond)
	go func() {
		for {
			select {
			case <-ticker.C:
				flush()
			case <-done:
				return
			}
		}
	}()
	progressRe := regexp.MustCompile(`^\s*[\d.,]+%`)
	for scanner.Scan() {
		line := scanner.Text()
		// linhas de progresso (geração de mundo) chegam aos milhares:
		// mantém só a mais recente de cada rajada
		batchMu.Lock()
		if progressRe.MatchString(line) && len(batch) > 0 && progressRe.MatchString(batch[len(batch)-1]) {
			batch[len(batch)-1] = line
		} else {
			batch = append(batch, line)
		}
		full := len(batch) >= 40
		batchMu.Unlock()
		if full {
			flush()
		}
		inst.mu.Lock()
		if m := reJoin.FindStringSubmatch(line); m != nil {
			inst.players[m[1]] = true
		}
		if m := reLeave.FindStringSubmatch(line); m != nil {
			delete(inst.players, m[1])
		}
		ready := inst.status == "iniciando" && reDone.MatchString(line)
		if ready {
			inst.status = "online"
		}
		inst.mu.Unlock()
		if ready {
			addr := ""
			if inst.Payload.Port > 0 {
				addr = fmt.Sprintf(":%d", inst.Payload.Port)
			}
			statusEvent(inst.ID, "online", map[string]any{"address": addr})
			inst.log("Servidor online.")
		}
	}
	close(done)
	ticker.Stop()
	flush()
}

func (inst *Instance) sendCommand(command string) error {
	inst.mu.Lock()
	defer inst.mu.Unlock()
	if inst.stdin == nil {
		return fmt.Errorf("servidor offline: inicie antes de enviar comandos")
	}
	_, err := io.WriteString(inst.stdin, command+"\n")
	return err
}

func (inst *Instance) stop(force bool) error {
	inst.mu.Lock()
	cmd := inst.cmd
	if cmd == nil || cmd.Process == nil {
		inst.status = "offline"
		inst.mu.Unlock()
		statusEvent(inst.ID, "offline", nil)
		return nil
	}
	inst.status = "parando"
	stdin := inst.stdin
	inst.mu.Unlock()
	statusEvent(inst.ID, "parando", nil)
	if force {
		killGroup(cmd)
		return nil
	}
	stopCmd := inst.Payload.Template.StopCommand
	if stopCmd == "" {
		stopCmd = "stop"
	}
	if stdin != nil {
		io.WriteString(stdin, stopCmd+"\n")
	}
	// aguarda até 30s pelo encerramento gracioso
	for i := 0; i < 60; i++ {
		time.Sleep(500 * time.Millisecond)
		inst.mu.Lock()
		alive := inst.cmd != nil
		inst.mu.Unlock()
		if !alive {
			return nil
		}
	}
	inst.log("Não encerrou em 30s; forçando.")
	killGroup(cmd)
	return nil
}

// killGroup mata o grupo inteiro (líder + filhos), com reserva no processo só.
func killGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		cmd.Process.Kill()
	}
}

// jogadores via query UDP (GameSpy4) do Minecraft, com reserva no console
func (inst *Instance) queryPlayers() (map[string]any, error) {
	inst.mu.Lock()
	names := []string{}
	for n := range inst.players {
		names = append(names, n)
	}
	status := inst.status
	inst.mu.Unlock()
	sort.Strings(names)
	result := map[string]any{"online": len(names), "names": names, "source": "console"}
	if status != "online" || inst.Payload.Port == 0 || os.Getenv("NEXANODE_QUERY") != "1" {
		return result, nil
	}
	conn, err := net.DialTimeout("udp", fmt.Sprintf("127.0.0.1:%d", inst.Payload.Port), 2*time.Second)
	if err != nil {
		return result, nil
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	session := []byte{0x01, 0x02, 0x03, 0x04}
	conn.Write(append([]byte{0xFE, 0xFD, 0x09}, session...))
	buf := make([]byte, 2048)
	n, err := conn.Read(buf)
	if err != nil || n < 6 {
		return result, nil
	}
	token, err := strconv.Atoi(strings.TrimRight(string(buf[5:n]), "\x00"))
	if err != nil {
		return result, nil
	}
	req := []byte{0xFE, 0xFD, 0x00}
	req = append(req, session...)
	var tb [4]byte
	binary.BigEndian.PutUint32(tb[:], uint32(token))
	req = append(req, tb[:]...)
	req = append(req, 0, 0, 0, 0)
	conn.Write(req)
	n, err = conn.Read(buf)
	if err != nil {
		return result, nil
	}
	parts := strings.Split(string(buf[:n]), "\x00")
	for i, part := range parts {
		if part == "numplayers" && i+1 < len(parts) {
			if v, err := strconv.Atoi(parts[i+1]); err == nil {
				result["online"] = v
			}
		}
		if part == "player_" {
			var list []string
			for _, name := range parts[i+2:] {
				if name == "" {
					break
				}
				list = append(list, name)
			}
			if len(list) > 0 {
				result["names"] = list
			}
			result["source"] = "query"
		}
	}
	return result, nil
}

// ---------------------------------------------------------------- métricas
func metricsLoop() {
	for {
		time.Sleep(10 * time.Second)
		instMu.Lock()
		list := make([]*Instance, 0, len(instances))
		for _, i := range instances {
			list = append(list, i)
		}
		instMu.Unlock()
		for _, inst := range list {
			cpu, ram := inst.processUsage()
			disk := inst.diskUsage()
			inst.mu.Lock()
			nPlayers, st := len(inst.players), inst.status
			inst.mu.Unlock()
			queueEvent(map[string]any{"type": "metrics", "serverId": inst.ID,
				"cpu": cpu, "ramMb": ram, "diskMb": disk, "players": nPlayers})
			if inst.Payload.DiskMb > 0 && disk > float64(inst.Payload.DiskMb) && st == "online" {
				inst.log("Aviso: disco acima do limite (%.0f MB de %d MB). Faça backup e limpe arquivos.", disk, inst.Payload.DiskMb)
			}
		}
		ramTotal, _ := hostResources()
		queueEvent(map[string]any{"type": "node_metrics", "cpu": hostCPU(), "ramMb": ramTotal, "diskMb": 0})
	}
}

var lastHostIdle, lastHostTotal uint64

func hostCPU() float64 {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "cpu ") {
			f := strings.Fields(line)[1:]
			var total, idle uint64
			for i, v := range f {
				n, _ := strconv.ParseUint(v, 10, 64)
				total += n
				if i == 3 || i == 4 {
					idle += n
				}
			}
			if lastHostTotal > 0 && total > lastHostTotal {
				usage := 100 * (1 - float64(idle-lastHostIdle)/float64(total-lastHostTotal))
				lastHostIdle, lastHostTotal = idle, total
				return usage
			}
			lastHostIdle, lastHostTotal = idle, total
		}
	}
	return 0
}
func (inst *Instance) processUsage() (cpuPct, ramMb float64) {
	inst.mu.Lock()
	cmd := inst.cmd
	inst.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return 0, 0
	}
	pid := cmd.Process.Pid
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid)); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "VmRSS:") {
				f := strings.Fields(line)
				if len(f) >= 2 {
					kb, _ := strconv.ParseFloat(f[1], 64)
					ramMb = kb / 1024
				}
			}
		}
	}
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		// comm pode ter espaços/parênteses: campos contam depois do último ')'
		rest := string(b)
		if i := strings.LastIndex(rest, ")"); i >= 0 {
			rest = rest[i+1:]
		}
		f := strings.Fields(rest) // f[0]=state(3) ... utime=14 -> f[11], stime=15 -> f[12]
		if len(f) > 12 {
			f = append([]string{"", "", ""}, f...) // realinha p/ índices originais
			utime, _ := strconv.ParseUint(f[13], 10, 64)
			stime, _ := strconv.ParseUint(f[14], 10, 64)
			total := utime + stime
			now := time.Now()
			if inst.lastCPU > 0 && now.After(inst.lastTime) {
				// USER_HZ=100 na prática em Linux x86_64/arm64
				cpuPct = float64(total-inst.lastCPU) / 100 / now.Sub(inst.lastTime).Seconds() * 100
			}
			inst.lastCPU = total
			inst.lastTime = now
		}
	}
	return
}
func (inst *Instance) diskUsage() float64 {
	inst.mu.Lock()
	if time.Since(inst.diskAt) < 30*time.Second {
		v := inst.diskMb
		inst.mu.Unlock()
		return v
	}
	inst.mu.Unlock()
	var total int64
	filepath.Walk(inst.Dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	v := float64(total) / 1048576
	inst.mu.Lock()
	inst.diskMb = v
	inst.diskAt = time.Now()
	inst.mu.Unlock()
	return v
}

// javaProxyArgs traduz HTTP(S)_PROXY do ambiente para propriedades do Java,
// para o Paperclip/instaladores baixarem dependências atrás de proxy.
func javaProxyArgs() []string {
	raw := os.Getenv("HTTPS_PROXY")
	if raw == "" {
		raw = os.Getenv("https_proxy")
	}
	if raw == "" {
		raw = os.Getenv("HTTP_PROXY")
	}
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return nil
	}
	port := u.Port()
	if port == "" {
		port = "3128"
	}
	args := []string{
		"-Dhttps.proxyHost=" + u.Hostname(), "-Dhttps.proxyPort=" + port,
		"-Dhttp.proxyHost=" + u.Hostname(), "-Dhttp.proxyPort=" + port,
		"-Djdk.http.auth.tunneling.disabledSchemes=",
		"-Djdk.http.auth.proxying.disabledSchemes=",
	}
	if u.User != nil {
		pass, _ := u.User.Password()
		args = append(args,
			"-Dhttps.proxyUser="+u.User.Username(), "-Dhttps.proxyPassword="+pass,
			"-Dhttp.proxyUser="+u.User.Username(), "-Dhttp.proxyPassword="+pass)
	}
	return args
}
