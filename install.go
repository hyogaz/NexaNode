package main

import (
	"archive/zip"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

func (inst *Instance) log(format string, args ...any) {
	consoleEvent(inst.ID, "[NexaNode] "+fmt.Sprintf(format, args...))
}
func (inst *Instance) progress(pct int) {
	statusEvent(inst.ID, "instalando", map[string]any{"installProgress": pct})
}

func download(url, dest string) error {
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("user-agent", "NexaHost-NexaNode/0.1.0")
	resp, err := (&http.Client{Timeout: 30 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("download %s: HTTP %d", url, resp.StatusCode)
	}
	os.MkdirAll(filepath.Dir(dest), 0o755)
	tmp := dest + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return err
	}
	f.Close()
	return os.Rename(tmp, dest)
}
func getJSON(url string, out any) error {
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("user-agent", "NexaHost-NexaNode/0.1.0")
	req.Header.Set("accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
func sha256File(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil))
}
func sha1File(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha1.New()
	io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil))
}

const maxUnzipBytes = 8 << 30 // teto anti zip-bomb (mundos grandes cabem)
func unzipTo(src, dest string) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer r.Close()
	var total int64
	for _, f := range r.File {
		target, err := jail(dest, f.Name)
		if err != nil {
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			continue
		} // symlink em zip = fuga da jail
		if f.FileInfo().IsDir() {
			os.MkdirAll(target, 0o755)
			continue
		}
		total += int64(f.UncompressedSize64)
		if total > maxUnzipBytes {
			return fmt.Errorf("arquivo descompactado passa de %d GB; recusado", maxUnzipBytes>>30)
		}
		os.MkdirAll(filepath.Dir(target), 0o755)
		relT, err := filepath.Rel(dest, target)
		if err != nil {
			continue
		}
		if _, err := jail(dest, relT); err != nil {
			continue
		}
		os.Remove(target) // não segue symlink pré-existente no destino
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, f.Mode()&0o777|0o200)
		if err != nil {
			rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, io.LimitReader(rc, maxUnzipBytes))
		out.Close()
		rc.Close()
		if copyErr != nil {
			return copyErr
		}
	}
	return nil
}
func untarTo(src, dest string) error {
	os.MkdirAll(dest, 0o755)
	cmd := exec.Command("tar", "-xf", src, "-C", dest)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("tar: %s", strings.TrimSpace(string(out)))
	}
	return nil
}
func jail(base, p string) (string, error) {
	for _, seg := range strings.Split(strings.ReplaceAll(p, "\\", "/"), "/") {
		if seg == ".." {
			return "", fmt.Errorf("caminho fora da instância: %s", p)
		}
	}
	clean := filepath.Clean("/" + strings.ReplaceAll(p, "\\", "/"))
	target := filepath.Join(base, clean)
	rel, err := filepath.Rel(base, target)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("caminho fora da instância: %s", p)
	}
	// symlink dentro da instância não pode apontar para fora dela
	if realBase, err := filepath.EvalSymlinks(base); err == nil {
		probe := target
		for {
			if real, err := filepath.EvalSymlinks(probe); err == nil {
				r, err := filepath.Rel(realBase, real)
				if err != nil || strings.HasPrefix(r, "..") {
					return "", fmt.Errorf("caminho fora da instância (symlink): %s", p)
				}
				break
			}
			parent := filepath.Dir(probe)
			if parent == probe {
				break
			}
			probe = parent
		}
	}
	return target, nil
}

// ---------------------------------------------------------------- instalação
func (inst *Instance) install() error {
	p := inst.Payload
	t := p.Template
	inst.progress(5)
	inst.log("Instalando %s (versão %s) — estratégia %s", t.Name, p.Version, t.Strategy)
	var err error
	switch t.Strategy {
	case "papermc":
		err = inst.installPaperMC(t.Project, p.Version)
	case "purpur":
		err = inst.installPurpur(p.Version)
	case "mojang":
		err = inst.installVanilla(p.Version)
	case "fabric":
		err = inst.installFabric(p.Version)
	case "quilt":
		err = inst.installQuilt(p.Version)
	case "forge-installer":
		err = inst.installForge(p.Version, false)
	case "neoforge-installer":
		err = inst.installForge(p.Version, true)
	case "github-release":
		err = inst.installGitHubRelease(t)
	case "direct-jar":
		err = download(t.URL, filepath.Join(inst.Dir, "server.jar"))
	case "geyser":
		err = download("https://download.geysermc.org/v2/projects/geyser/versions/latest/builds/latest/downloads/standalone",
			filepath.Join(inst.Dir, "server.jar"))
	case "terraria":
		err = inst.installTerraria(p.Version)
	case "openttd":
		err = inst.installOpenTTD(p.Version)
	case "bedrock":
		err = inst.installBedrock()
	case "factorio":
		err = inst.installFactorio(p.Version)
	case "steamcmd":
		err = inst.installSteamCMD(t.SteamApp)
	case "manual":
		inst.writeBaseConfig()
		statusEvent(inst.ID, "manual_pendente", map[string]any{"installProgress": 100})
		inst.log("%s exige arquivos seus: %s Envie pela aba Arquivos e depois inicie.", t.Name, t.Notes)
		return nil
	default:
		err = fmt.Errorf("estratégia desconhecida: %s", t.Strategy)
	}
	if err != nil {
		statusEvent(inst.ID, "erro", map[string]any{"error": err.Error()})
		inst.log("Falha na instalação: %v", err)
		return err
	}
	inst.progress(90)
	inst.writeBaseConfig()
	inst.progress(100)
	statusEvent(inst.ID, "offline", map[string]any{"installProgress": 100, "error": ""})
	inst.log("%s instalado. Porta %d/%s.", t.Name, p.Port, t.Protocol)
	return nil
}

func (inst *Instance) installPaperMC(project, version string) error {
	if version == "" || version == "latest" {
		var proj struct {
			Versions map[string][]string `json:"versions"`
		}
		if err := getJSON("https://fill.papermc.io/v3/projects/"+project, &proj); err != nil {
			return err
		}
		var stable []string
		for _, list := range proj.Versions {
			for _, v := range list {
				if !strings.Contains(v, "-") {
					stable = append(stable, v)
				}
			}
		}
		sort.Slice(stable, func(i, j int) bool { return versionLess(stable[j], stable[i]) })
		if len(stable) == 0 {
			return fmt.Errorf("nenhuma versão estável de %s", project)
		}
		version = stable[0]
		inst.Payload.Version = version
	}
	var build struct {
		Downloads map[string]struct {
			Name      string `json:"name"`
			URL       string `json:"url"`
			Checksums struct {
				Sha256 string `json:"sha256"`
			} `json:"checksums"`
		} `json:"downloads"`
	}
	url := fmt.Sprintf("https://fill.papermc.io/v3/projects/%s/versions/%s/builds/latest", project, version)
	if err := getJSON(url, &build); err != nil {
		return err
	}
	dl, ok := build.Downloads["server:default"]
	if !ok {
		return fmt.Errorf("build sem download server:default")
	}
	inst.progress(30)
	dest := filepath.Join(inst.Dir, "server.jar")
	if err := download(dl.URL, dest); err != nil {
		return err
	}
	if dl.Checksums.Sha256 != "" && sha256File(dest) != dl.Checksums.Sha256 {
		return fmt.Errorf("checksum SHA-256 não confere para %s", dl.Name)
	}
	inst.log("Baixado %s (SHA-256 conferido).", dl.Name)
	// Paperclip baixa o jar vanilla da Mojang no 1º boot; pré-baixamos pelo
	// NexaNode (rede do agente) para o cache, assim o Java não precisa de rede.
	if project == "paper" || project == "folia" || project == "waterfall" {
		cache := filepath.Join(inst.Dir, "cache", "mojang_"+version+".jar")
		if err := inst.downloadVanillaJar(version, cache); err != nil {
			inst.log("Aviso: não pré-baixei o jar da Mojang (%v); o Paperclip tentará no primeiro boot.", err)
		} else {
			inst.log("Jar oficial da Mojang em cache para o Paperclip.")
		}
	}
	return nil
}
func versionLess(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		na, _ := strconv.Atoi(pa[i])
		nb, _ := strconv.Atoi(pb[i])
		if na != nb {
			return na < nb
		}
	}
	return len(pa) < len(pb)
}
func (inst *Instance) installPurpur(version string) error {
	if version == "" || version == "latest" {
		var meta struct {
			Metadata struct {
				Current string `json:"current"`
			} `json:"metadata"`
		}
		if err := getJSON("https://api.purpurmc.org/v2/purpur", &meta); err != nil {
			return err
		}
		version = meta.Metadata.Current
		inst.Payload.Version = version
	}
	inst.progress(30)
	return download(fmt.Sprintf("https://api.purpurmc.org/v2/purpur/%s/latest/download", version),
		filepath.Join(inst.Dir, "server.jar"))
}
func (inst *Instance) downloadVanillaJar(version, dest string) error {
	var manifest struct {
		Versions []struct{ ID, URL string } `json:"versions"`
	}
	if err := getJSON("https://piston-meta.mojang.com/mc/game/version_manifest_v2.json", &manifest); err != nil {
		return err
	}
	var vurl string
	for _, v := range manifest.Versions {
		if v.ID == version {
			vurl = v.URL
		}
	}
	if vurl == "" {
		return fmt.Errorf("versão %s não existe no manifesto da Mojang", version)
	}
	var detail struct {
		Downloads struct {
			Server struct{ URL, Sha1 string } `json:"server"`
		} `json:"downloads"`
	}
	if err := getJSON(vurl, &detail); err != nil {
		return err
	}
	if err := download(detail.Downloads.Server.URL, dest); err != nil {
		return err
	}
	if detail.Downloads.Server.Sha1 != "" && sha1File(dest) != detail.Downloads.Server.Sha1 {
		return fmt.Errorf("checksum SHA-1 não confere")
	}
	return nil
}
func (inst *Instance) installVanilla(version string) error {
	var manifest struct {
		Latest struct {
			Release string `json:"release"`
		} `json:"latest"`
		Versions []struct{ ID, URL string } `json:"versions"`
	}
	if err := getJSON("https://piston-meta.mojang.com/mc/game/version_manifest_v2.json", &manifest); err != nil {
		return err
	}
	if version == "" || version == "latest" {
		version = manifest.Latest.Release
		inst.Payload.Version = version
	}
	var vurl string
	for _, v := range manifest.Versions {
		if v.ID == version {
			vurl = v.URL
		}
	}
	if vurl == "" {
		return fmt.Errorf("versão %s não existe no manifesto da Mojang", version)
	}
	var detail struct {
		Downloads struct {
			Server struct{ URL, Sha1 string } `json:"server"`
		} `json:"downloads"`
	}
	if err := getJSON(vurl, &detail); err != nil {
		return err
	}
	inst.progress(30)
	dest := filepath.Join(inst.Dir, "server.jar")
	if err := download(detail.Downloads.Server.URL, dest); err != nil {
		return err
	}
	if detail.Downloads.Server.Sha1 != "" && sha1File(dest) != detail.Downloads.Server.Sha1 {
		return fmt.Errorf("checksum SHA-1 não confere")
	}
	return nil
}
func (inst *Instance) installFabric(version string) error {
	if version == "" || version == "latest" {
		var games []struct {
			Version string `json:"version"`
			Stable  bool   `json:"stable"`
		}
		if err := getJSON("https://meta.fabricmc.net/v2/versions/game", &games); err != nil {
			return err
		}
		for _, g := range games {
			if g.Stable {
				version = g.Version
				break
			}
		}
		inst.Payload.Version = version
	}
	var loaders []struct {
		Loader struct {
			Version string `json:"version"`
		} `json:"loader"`
	}
	if err := getJSON("https://meta.fabricmc.net/v2/versions/loader/"+version, &loaders); err != nil {
		return err
	}
	var installers []struct {
		Version string `json:"version"`
		Stable  bool   `json:"stable"`
	}
	if err := getJSON("https://meta.fabricmc.net/v2/versions/installer", &installers); err != nil {
		return err
	}
	if len(loaders) == 0 || len(installers) == 0 {
		return fmt.Errorf("Fabric sem loader/instalador para %s", version)
	}
	inst.progress(30)
	url := fmt.Sprintf("https://meta.fabricmc.net/v2/versions/loader/%s/%s/%s/server/jar",
		version, loaders[0].Loader.Version, installers[0].Version)
	return download(url, filepath.Join(inst.Dir, "server.jar"))
}
func (inst *Instance) installQuilt(version string) error {
	java, err := inst.ensureJava()
	if err != nil {
		return err
	}
	installer := filepath.Join(inst.Dir, "quilt-installer.jar")
	if err := download("https://maven.quiltmc.org/repository/release/org/quiltmc/quilt-installer/0.9.2/quilt-installer-0.9.2.jar", installer); err != nil {
		return err
	}
	if version == "" {
		version = "latest"
	}
	cmd := exec.Command(java, "-jar", installer, "install", "server", version, "--download-server", "--install-dir="+inst.Dir)
	cmd.Dir = inst.Dir
	cmd.Env = inst.serverEnv() // HOME gravável (SteamCMD/Java escrevem em ~/.steam, ~/.cache)
	out, err := cmd.CombinedOutput()
	inst.log("quilt-installer: %s", strings.TrimSpace(string(out)))
	if err != nil {
		return err
	}
	// o launcher gerado vira server.jar
	filepath.Walk(inst.Dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && strings.Contains(info.Name(), "quilt-server-launcher") && strings.HasSuffix(p, ".jar") {
			os.Rename(p, filepath.Join(inst.Dir, "server.jar"))
		}
		return nil
	})
	return nil
}
func (inst *Instance) installForge(version string, neo bool) error {
	java, err := inst.ensureJava()
	if err != nil {
		return err
	}
	var url string
	if neo {
		if version == "" || version == "latest" {
			return fmt.Errorf("informe a versão do NeoForge (ex.: 21.1.90) ao criar o servidor")
		}
		url = fmt.Sprintf("https://maven.neoforged.net/releases/net/neoforged/neoforge/%s/neoforge-%s-installer.jar", version, version)
	} else {
		if version == "" || version == "latest" || !strings.Contains(version, "-") {
			return fmt.Errorf("informe a versão completa do Forge (ex.: 1.21.1-52.0.0) ao criar o servidor")
		}
		url = fmt.Sprintf("https://maven.minecraftforge.net/net/minecraftforge/forge/%s/forge-%s-installer.jar", version, version)
	}
	installer := filepath.Join(inst.Dir, "installer.jar")
	if err := download(url, installer); err != nil {
		return err
	}
	inst.progress(50)
	cmd := exec.Command(java, "-jar", installer, "--installServer")
	cmd.Dir = inst.Dir
	cmd.Env = inst.serverEnv() // HOME gravável (SteamCMD/Java escrevem em ~/.steam, ~/.cache)
	out, err := cmd.CombinedOutput()
	inst.log("instalador: %s", lastLines(string(out), 5))
	if err != nil {
		return fmt.Errorf("instalador falhou: %v", err)
	}
	return nil
}
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " · ")
}
func (inst *Instance) installGitHubRelease(t Template) error {
	var raw map[string]any
	if err := getJSON("https://api.github.com/repos/"+t.Repo+"/releases/latest", &raw); err != nil {
		return err
	}
	pattern := regexp.MustCompile("(?i)" + t.AssetPattern)
	assets, _ := raw["assets"].([]any)
	for _, a := range assets {
		m, _ := a.(map[string]any)
		name, _ := m["name"].(string)
		url, _ := m["browser_download_url"].(string)
		if !pattern.MatchString(name) {
			continue
		}
		inst.progress(30)
		inst.log("Baixando %s de %s (%v).", name, t.Repo, raw["tag_name"])
		dest := filepath.Join(inst.Dir, name)
		if err := download(url, dest); err != nil {
			return err
		}
		if strings.HasSuffix(strings.ToLower(name), ".zip") {
			if err := unzipTo(dest, inst.Dir); err != nil {
				return err
			}
			os.Remove(dest)
		} else if strings.HasSuffix(strings.ToLower(name), ".jar") && name != "server.jar" {
			os.Rename(dest, filepath.Join(inst.Dir, "server.jar"))
		}
		return nil
	}
	return fmt.Errorf("nenhum arquivo da release mais recente de %s casa com %s", t.Repo, t.AssetPattern)
}
func (inst *Instance) installTerraria(version string) error {
	digits := regexp.MustCompile(`\D`).ReplaceAllString(version, "")
	candidates := []string{}
	if digits != "" && version != "latest" {
		candidates = append(candidates, digits)
	}
	for v := 1460; v >= 1449; v-- {
		candidates = append(candidates, strconv.Itoa(v))
	}
	var lastErr error
	for _, v := range candidates {
		url := fmt.Sprintf("https://terraria.org/api/download/pc-dedicated-server/terraria-server-%s.zip", v)
		zipPath := filepath.Join(inst.Dir, "terraria.zip")
		inst.progress(30)
		if err := download(url, zipPath); err != nil {
			lastErr = err
			continue
		}
		if err := unzipTo(zipPath, inst.Dir); err != nil {
			return err
		}
		os.Remove(zipPath)
		// localiza o binário Linux e sobe para a raiz da instância
		found := ""
		filepath.Walk(inst.Dir, func(p string, info os.FileInfo, err error) error {
			if err == nil && info.Name() == "TerrariaServer.bin.x86_64" {
				found = p
			}
			return nil
		})
		if found == "" {
			return fmt.Errorf("binário Linux do Terraria não encontrado no zip %s", v)
		}
		srcDir := filepath.Dir(found)
		entries, _ := os.ReadDir(srcDir)
		for _, e := range entries {
			os.Rename(filepath.Join(srcDir, e.Name()), filepath.Join(inst.Dir, e.Name()))
		}
		os.Chmod(filepath.Join(inst.Dir, "TerrariaServer.bin.x86_64"), 0o755)
		inst.Payload.Version = v
		inst.log("Terraria dedicado %s instalado.", v)
		return nil
	}
	return fmt.Errorf("não foi possível baixar o servidor do Terraria: %v", lastErr)
}
func (inst *Instance) installOpenTTD(version string) error {
	if version == "" || version == "latest" {
		version = "14.1"
		inst.Payload.Version = version
	}
	arch := "amd64"
	if runtime.GOARCH == "arm64" {
		arch = "arm64"
	}
	url := fmt.Sprintf("https://cdn.openttd.org/openttd-releases/%s/openttd-%s-linux-generic-%s.tar.xz", version, version, arch)
	tarPath := filepath.Join(inst.Dir, "openttd.tar.xz")
	inst.progress(30)
	if err := download(url, tarPath); err != nil {
		return err
	}
	if err := untarTo(tarPath, inst.Dir); err != nil {
		return err
	}
	os.Remove(tarPath)
	// achata openttd-<versão>-linux-generic-<arch>/
	entries, _ := os.ReadDir(inst.Dir)
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "openttd-") {
			sub, _ := os.ReadDir(filepath.Join(inst.Dir, e.Name()))
			for _, s := range sub {
				os.Rename(filepath.Join(inst.Dir, e.Name(), s.Name()), filepath.Join(inst.Dir, s.Name()))
			}
			os.Remove(filepath.Join(inst.Dir, e.Name()))
		}
	}
	os.Chmod(filepath.Join(inst.Dir, "openttd"), 0o755)
	return nil
}
func (inst *Instance) installBedrock() error {
	resp, err := client.Get("https://www.minecraft.net/en-us/download/server/bedrock")
	if err != nil {
		return err
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	m := regexp.MustCompile(`https://[^"']*bedrock-server-[^"']*\.zip`).FindString(string(body))
	if m == "" {
		return fmt.Errorf("link oficial do Bedrock não encontrado na página da Mojang (pode exigir aceite manual); baixe em minecraft.net e envie o zip pela aba Arquivos")
	}
	zipPath := filepath.Join(inst.Dir, "bedrock.zip")
	if err := download(m, zipPath); err != nil {
		return err
	}
	if err := unzipTo(zipPath, inst.Dir); err != nil {
		return err
	}
	os.Remove(zipPath)
	os.Chmod(filepath.Join(inst.Dir, "bedrock_server"), 0o755)
	return nil
}
func (inst *Instance) installFactorio(version string) error {
	if version == "" {
		version = "stable"
	}
	url := fmt.Sprintf("https://factorio.com/get-download/%s/headless/linux64", version)
	tarPath := filepath.Join(inst.Dir, "factorio.tar.xz")
	if err := download(url, tarPath); err != nil {
		return fmt.Errorf("download do Factorio headless falhou (versões podem exigir conta vinculada): %v", err)
	}
	if err := untarTo(tarPath, inst.Dir); err != nil {
		return err
	}
	os.Remove(tarPath)
	return nil
}
func (inst *Instance) installSteamCMD(appID int) error {
	steamcmd, err := exec.LookPath("steamcmd")
	if err != nil {
		dir := filepath.Join(dataDir, "steamcmd")
		if _, err := os.Stat(filepath.Join(dir, "steamcmd.sh")); err != nil {
			tarPath := filepath.Join(dataDir, "steamcmd.tar.gz")
			if err := download("https://steamcdn-a.akamaihd.net/client/installer/steamcmd_linux.tar.gz", tarPath); err != nil {
				return err
			}
			if err := untarTo(tarPath, dir); err != nil {
				return err
			}
		}
		steamcmd = filepath.Join(dir, "steamcmd.sh")
	}
	inst.progress(40)
	cmd := exec.Command(steamcmd, "+force_install_dir", inst.Dir, "+login", "anonymous",
		"+app_update", strconv.Itoa(appID), "validate", "+quit")
	cmd.Dir = inst.Dir
	cmd.Env = inst.serverEnv() // HOME gravável (SteamCMD/Java escrevem em ~/.steam, ~/.cache)
	out, err := cmd.CombinedOutput()
	inst.log("SteamCMD: %s", lastLines(string(out), 5))
	if err != nil {
		return fmt.Errorf("SteamCMD falhou: %v", err)
	}
	return nil
}

// ---------------------------------------------------------------- Java
func (inst *Instance) ensureJava() (string, error) {
	if v := os.Getenv("NEXANODE_JAVA"); v != "" {
		return v, nil
	}
	want := 21
	if inst.Payload.Template.Runtime == "java17" {
		want = 17
	}
	bundled := filepath.Join(dataDir, "runtimes", fmt.Sprintf("java%d", want), "bin", "java")
	if _, err := os.Stat(bundled); err == nil {
		return bundled, nil
	}
	if p, err := exec.LookPath("java"); err == nil {
		out, _ := exec.Command(p, "-version").CombinedOutput()
		if strings.Contains(string(out), fmt.Sprintf(`"%d.`, want)) || want == 17 {
			return p, nil
		}
		inst.log("Java do sistema não é %d; baixando Temurin %d (Eclipse Adoptium)…", want, want)
	} else {
		inst.log("Java não encontrado; baixando Temurin %d (Eclipse Adoptium)…", want)
	}
	arch := "x64"
	if runtime.GOARCH == "arm64" {
		arch = "aarch64"
	}
	url := fmt.Sprintf("https://api.adoptium.net/v3/binary/latest/%d/ga/linux/%s/jre/hotspot/normal/eclipse", want, arch)
	tarPath := filepath.Join(dataDir, "runtimes", fmt.Sprintf("jre%d.tar.gz", want))
	os.MkdirAll(filepath.Dir(tarPath), 0o755)
	if err := download(url, tarPath); err != nil {
		return "", fmt.Errorf("baixar Java %d: %v", want, err)
	}
	dest := filepath.Join(dataDir, "runtimes", fmt.Sprintf("java%d", want))
	os.MkdirAll(dest, 0o755)
	cmd := exec.Command("tar", "-xzf", tarPath, "-C", dest, "--strip-components=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("extrair Java: %s", strings.TrimSpace(string(out)))
	}
	os.Remove(tarPath)
	return bundled, nil
}

// ---------------------------------------------------------------- configuração base

// terrariaWorldSize valida o tamanho do mundo (autocreate do Terraria):
// 1=pequeno, 2=médio, 3=grande. Ausente/inválido cai no padrão grande (3),
// que é o pedido do Senhor e o padrão do painel.
func terrariaWorldSize(v int) int {
	if v >= 1 && v <= 3 {
		return v
	}
	return 3
}

// terrariaSeedLine monta a linha seed= do serverconfig (1.4.5.8).
// Com mal escolhido (1=Corrupção, 2=Carmesim) usa o formato pontuado
// oficial tamanho.dificuldade(+1).mal.especiais.identificador, testado
// em servidor real: é ele que fixa o mal (não há chave evil= no config).
// Mal aleatório: semente simples e a dificuldade vai na chave difficulty=.
// Semente já pontuada do dono é respeitada como veio.
func terrariaSeedLine(p Payload) string {
	seed := strings.TrimSpace(strings.NewReplacer("\n", " ", "\r", " ", "=", " ").Replace(p.WorldSeed))
	if len(seed) > 40 {
		seed = seed[:40]
	}
	if seed == "" {
		return ""
	}
	if matched, _ := regexp.MatchString(`^[123]\.[1234]\.[12]\..+`, seed); matched {
		return seed
	}
	if p.WorldEvil == 1 || p.WorldEvil == 2 {
		diff := p.WorldDifficulty
		if diff < 0 || diff > 3 {
			diff = 0
		}
		return fmt.Sprintf("%d.%d.%d.0.%s", terrariaWorldSize(p.WorldSize), diff+1, p.WorldEvil, seed)
	}
	return seed
}

func terrariaDifficulty(v int) int {
	if v >= 0 && v <= 3 {
		return v
	}
	return 0
}

// syncTerrariaConfig garante o serverconfig.txt com autocreate, difficulty
// e seed das opções do mundo. Se o config já existe, atualiza só essas
// linhas (valem no próximo mundo gerado) e preserva o resto; o mundo
// existente (.wld) nunca é apagado nem alterado.
func (inst *Instance) syncTerrariaConfig() {
	p := inst.Payload
	size := terrariaWorldSize(p.WorldSize)
	worldsDir := filepath.Join(inst.Dir, "worlds")
	os.MkdirAll(worldsDir, 0o755)
	cfgPath := filepath.Join(inst.Dir, "serverconfig.txt")
	seed := terrariaSeedLine(p)
	lines := map[string]string{
		"autocreate": strconv.Itoa(size),
		"difficulty": strconv.Itoa(terrariaDifficulty(p.WorldDifficulty)),
	}
	if seed != "" {
		lines["seed"] = seed
	}
	b, err := os.ReadFile(cfgPath)
	if err != nil {
		seedLine := ""
		if seed != "" {
			seedLine = "seed=" + seed + "\n"
		}
		os.WriteFile(cfgPath, []byte(fmt.Sprintf(
			"world=%s\nworldpath=%s\nautocreate=%d\ndifficulty=%d\n%sport=%d\nmaxplayers=%d\nmotd=%s\nsecure=1\nlanguage=pt-BR\n",
			filepath.Join(worldsDir, "nexahost.wld"), worldsDir,
			size, terrariaDifficulty(p.WorldDifficulty), seedLine, p.Port, p.MaxPlayers, p.Name)), 0o644)
		return
	}
	content := string(b)
	for key, val := range lines {
		line := key + "=" + val
		re := regexp.MustCompile(`(?m)^` + key + `=.*$`)
		if re.MatchString(content) {
			content = re.ReplaceAllString(content, line)
		} else {
			if !strings.HasSuffix(content, "\n") {
				content += "\n"
			}
			content += line + "\n"
		}
	}
	if content != string(b) {
		os.WriteFile(cfgPath, []byte(content), 0o644)
	}
}

func (inst *Instance) writeBaseConfig() {
	p := inst.Payload
	t := p.Template
	writeIfAbsent := func(name, content string) {
		path := filepath.Join(inst.Dir, name)
		if _, err := os.Stat(path); err == nil {
			return
		}
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte(content), 0o644)
	}
	switch {
	case strings.HasPrefix(t.Game, "Minecraft Java") || t.ID == "nukkit" || t.ID == "powernukkitx" || t.ID == "pocketmine":
		// Criar o servidor no NexaHost implica aceitar a EULA da Mojang (minecraft.net/eula).
		writeIfAbsent("eula.txt", "# Aceito ao criar o servidor no NexaHost — https://aka.ms/MinecraftEULA\neula=true\n")
		writeIfAbsent("server.properties", fmt.Sprintf(
			"server-port=%d\nquery.port=%d\nenable-query=true\nmax-players=%d\nmotd=%s\nonline-mode=true\nview-distance=8\nsimulation-distance=6\n",
			p.Port, p.Port, p.MaxPlayers, p.Name))
	case t.ID == "velocity" || t.ID == "bungeecord" || t.ID == "waterfall":
		writeIfAbsent("velocity.toml", fmt.Sprintf("bind = \"0.0.0.0:%d\"\nmotd = \"%s\"\nshow-max-players = %d\nonline-mode = true\n", p.Port, p.Name, p.MaxPlayers))
		writeIfAbsent("config.yml", fmt.Sprintf("listeners:\n- host: 0.0.0.0:%d\n  max_players: %d\n  motd: '%s'\nonline_mode: true\n", p.Port, p.MaxPlayers, p.Name))
	case t.Game == "Terraria":
		inst.syncTerrariaConfig()
	case t.ID == "bedrock":
		writeIfAbsent("server.properties", fmt.Sprintf(
			"server-name=%s\nserver-port=%d\nmax-players=%d\ngamemode=survival\n", p.Name, p.Port, p.MaxPlayers))
	case t.ID == "geyser":
		writeIfAbsent("config.yml", fmt.Sprintf(
			"bedrock:\n  address: 0.0.0.0\n  port: %d\nremote:\n  address: 127.0.0.1\n  port: 25565\n  auth-type: online\n", p.Port))
	}
	for _, addon := range t.Addons {
		os.MkdirAll(filepath.Join(inst.Dir, addon), 0o755)
	}
}
