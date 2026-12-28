package main

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ---------------------------------------------------------------- arquivos (jail por instância)
func (inst *Instance) fileOp(op string, p Payload) (map[string]any, error) {
	switch op {
	case "list":
		dir, err := jail(inst.Dir, p.Path)
		if err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		type item struct {
			Name     string `json:"name"`
			Dir      bool   `json:"dir"`
			Size     int64  `json:"size"`
			Modified int64  `json:"modified"`
		}
		items := []item{}
		for _, e := range entries {
			info, _ := e.Info()
			var size, mod int64
			if info != nil {
				size = info.Size()
				mod = info.ModTime().UnixMilli()
			}
			items = append(items, item{e.Name(), e.IsDir(), size, mod})
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].Dir != items[j].Dir {
				return items[i].Dir
			}
			return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
		})
		return map[string]any{"path": p.Path, "items": items}, nil
	case "read":
		file, err := jail(inst.Dir, p.Path)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(file)
		if err != nil {
			return nil, err
		}
		if info.Size() > 2*1024*1024 {
			return nil, fmt.Errorf("arquivo grande demais para o editor (máx. 2 MB); baixe o arquivo")
		}
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		return map[string]any{"path": p.Path, "content": string(b)}, nil
	case "write":
		file, err := jail(inst.Dir, p.Path)
		if err != nil {
			return nil, err
		}
		os.MkdirAll(filepath.Dir(file), 0o755)
		return map[string]any{"ok": true}, os.WriteFile(file, []byte(p.Content), 0o644)
	case "mkdir":
		dir, err := jail(inst.Dir, p.Path)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, os.MkdirAll(dir, 0o755)
	case "rename":
		from, err := jail(inst.Dir, p.From)
		if err != nil {
			return nil, err
		}
		to, err := jail(inst.Dir, p.To)
		if err != nil {
			return nil, err
		}
		os.MkdirAll(filepath.Dir(to), 0o755)
		return map[string]any{"ok": true}, os.Rename(from, to)
	case "delete":
		target, err := jail(inst.Dir, p.Path)
		if err != nil {
			return nil, err
		}
		if target == inst.Dir {
			return nil, fmt.Errorf("não é possível excluir a raiz da instância")
		}
		return map[string]any{"ok": true}, os.RemoveAll(target)
	case "compress":
		src, err := jail(inst.Dir, p.Path)
		if err != nil {
			return nil, err
		}
		dest := src + ".zip"
		if err := zipPath(src, dest, inst.Dir); err != nil {
			return nil, err
		}
		rel, _ := filepath.Rel(inst.Dir, dest)
		return map[string]any{"ok": true, "file": rel}, nil
	case "extract":
		src, err := jail(inst.Dir, p.Path)
		if err != nil {
			return nil, err
		}
		dest := filepath.Dir(src)
		if p.To != "" {
			dest, err = jail(inst.Dir, p.To)
			if err != nil {
				return nil, err
			}
		}
		return map[string]any{"ok": true}, unzipTo(src, dest)
	case "upload":
		file, err := jail(inst.Dir, p.Path)
		if err != nil {
			return nil, err
		}
		data, err := base64.StdEncoding.DecodeString(p.DataBase64)
		if err != nil {
			return nil, err
		}
		os.MkdirAll(filepath.Dir(file), 0o755)
		if err := os.WriteFile(file, data, 0o644); err != nil {
			return nil, err
		}
		inst.log("Arquivo recebido: %s (%.1f MB).", p.Path, float64(len(data))/1048576)
		return map[string]any{"ok": true, "size": len(data)}, nil
	case "download":
		file, err := jail(inst.Dir, p.Path)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(file)
		if err != nil {
			return nil, err
		}
		if info.Size() > 64*1024*1024 {
			return nil, fmt.Errorf("arquivo maior que 64 MB: compacte em ZIP ou use backup")
		}
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		return map[string]any{"dataBase64": base64.StdEncoding.EncodeToString(b)}, nil
	}
	return nil, fmt.Errorf("operação de arquivo desconhecida: %s", op)
}

func zipPath(src, dest, base string) error {
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer out.Close()
	w := zip.NewWriter(out)
	defer w.Close()
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		hdr, _ := zip.FileInfoHeader(info)
		hdr.Name = filepath.Base(src)
		hdr.Method = zip.Deflate
		fw, _ := w.CreateHeader(hdr)
		f, _ := os.Open(src)
		defer f.Close()
		_, err = io.Copy(fw, f)
		return err
	}
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(base, p)
		hdr, _ := zip.FileInfoHeader(info)
		hdr.Name = rel
		hdr.Method = zip.Deflate
		fw, _ := w.CreateHeader(hdr)
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		io.Copy(fw, f)
		f.Close()
		return nil
	})
}

func (inst *Instance) downloadTo(url, relPath string) error {
	if !strings.HasPrefix(url, "https://") {
		return fmt.Errorf("download só por HTTPS")
	}
	dest, err := jail(inst.Dir, relPath)
	if err != nil {
		return err
	}
	inst.log("Baixando %s…", filepath.Base(relPath))
	if err := download(url, dest); err != nil {
		return err
	}
	inst.log("Instalado: %s. Reinicie o servidor para carregar.", relPath)
	return nil
}

// ---------------------------------------------------------------- backups
func (inst *Instance) backupCreate(p Payload) error {
	inst.mu.Lock()
	online := inst.status == "online"
	inst.mu.Unlock()
	if online {
		// salva o mundo antes de compactar, conforme o jogo
		switch {
		case strings.HasPrefix(inst.Payload.Template.Game, "Minecraft"):
			inst.sendCommand("save-all flush")
		case inst.Payload.Template.Game == "Terraria":
			inst.sendCommand("save")
		}
		time.Sleep(2 * time.Second)
	}
	tmp := filepath.Join(dataDir, "backup-"+p.BackupID+".zip")
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	w := zip.NewWriter(out)
	manifest := fmt.Sprintf("NexaHost backup\nservidor: %s\nsoftware: %s %s\ndata: %s\n",
		inst.Payload.Name, inst.Payload.Template.Name, inst.Payload.Version, time.Now().Format(time.RFC3339))
	mw, _ := w.Create("nexahost-backup.txt")
	mw.Write([]byte(manifest))
	skip := map[string]bool{"logs": true, "cache": true, ".nexa-pid": true}
	filepath.Walk(inst.Dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(inst.Dir, path)
		parts := strings.Split(rel, string(filepath.Separator))
		if skip[parts[0]] {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if info.IsDir() {
			return nil
		}
		hdr, _ := zip.FileInfoHeader(info)
		hdr.Name = rel
		hdr.Method = zip.Deflate
		fw, _ := w.CreateHeader(hdr)
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		io.Copy(fw, f)
		f.Close()
		return nil
	})
	w.Close()
	out.Close()
	defer os.Remove(tmp)
	// envia ao painel (persistência independente desta máquina)
	data, err := os.ReadFile(tmp)
	if err != nil {
		return err
	}
	req, _ := http.NewRequest("POST", p.UploadURL, bytes.NewReader(data))
	req.Header.Set("x-backup-token", p.UploadToken)
	req.Header.Set("content-type", "application/zip")
	resp, err := (&http.Client{Timeout: 30 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("painel recusou o backup: %s", strings.TrimSpace(string(body)))
	}
	inst.log("Backup enviado ao painel (%.1f MB).", float64(len(data))/1048576)
	return nil
}

func (inst *Instance) backupRestore(p Payload) error {
	inst.mu.Lock()
	running := inst.status == "online" || inst.status == "iniciando"
	inst.mu.Unlock()
	if running {
		inst.log("Parando o servidor para restaurar o backup…")
		inst.stop(false)
	}
	tmp := filepath.Join(dataDir, "restore-"+inst.ID+".zip")
	req, _ := http.NewRequest("GET", p.DownloadURL, nil)
	req.Header.Set("x-backup-token", p.DownloadToken)
	resp, err := (&http.Client{Timeout: 30 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("download do backup: HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	io.Copy(f, resp.Body)
	f.Close()
	defer os.Remove(tmp)
	if err := unzipTo(tmp, inst.Dir); err != nil {
		return err
	}
	inst.log("Backup restaurado. Inicie o servidor quando quiser.")
	statusEvent(inst.ID, "offline", nil)
	return nil
}

var zipPathFn = zipPath
