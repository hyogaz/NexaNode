package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func terrariaInst(t *testing.T, worldSize int) *Instance {
	t.Helper()
	return &Instance{ID: "teste", Dir: t.TempDir(), status: "offline",
		players: map[string]bool{},
		Payload: Payload{Name: "Teste", Port: 25565, MaxPlayers: 20, WorldSize: worldSize,
			Template: Template{ID: "terraria", Game: "Terraria", Name: "Terraria Vanilla"}}}
}

func TestTerrariaAutocreatePorTamanho(t *testing.T) {
	for _, size := range []int{1, 2, 3} {
		inst := terrariaInst(t, size)
		inst.writeBaseConfig()
		b, err := os.ReadFile(filepath.Join(inst.Dir, "serverconfig.txt"))
		if err != nil {
			t.Fatalf("tamanho %d: %v", size, err)
		}
		want := "autocreate=" + string(rune('0'+size))
		if !strings.Contains(string(b), want) {
			t.Fatalf("tamanho %d: serverconfig sem %q:\n%s", size, want, b)
		}
	}
	// ausente/inválido cai no padrão grande (3)
	for _, size := range []int{0, 9, -1} {
		inst := terrariaInst(t, size)
		inst.writeBaseConfig()
		b, _ := os.ReadFile(filepath.Join(inst.Dir, "serverconfig.txt"))
		if !strings.Contains(string(b), "autocreate=3") {
			t.Fatalf("tamanho inválido %d deveria virar autocreate=3:\n%s", size, b)
		}
	}
}

func TestTerrariaTrocaTamanhoSemApagarMundo(t *testing.T) {
	inst := terrariaInst(t, 1)
	inst.writeBaseConfig()
	// mundo já gerado + config editado à mão
	world := filepath.Join(inst.Dir, "worlds", "nexahost.wld")
	os.WriteFile(world, []byte("mundo-existente"), 0o644)
	cfg := filepath.Join(inst.Dir, "serverconfig.txt")
	b, _ := os.ReadFile(cfg)
	os.WriteFile(cfg, append(b, []byte("password=segredo-do-dono\n")...), 0o644)

	// dono muda pra grande e reinicia: sync atualiza autocreate, preserva
	// o resto do config e NÃO apaga o mundo existente
	inst.Payload.WorldSize = 3
	inst.syncTerrariaConfig()
	b, _ = os.ReadFile(cfg)
	if !strings.Contains(string(b), "autocreate=3") || strings.Contains(string(b), "autocreate=1") {
		t.Fatalf("autocreate não atualizado:\n%s", b)
	}
	if !strings.Contains(string(b), "password=segredo-do-dono") {
		t.Fatalf("config do dono foi perdido:\n%s", b)
	}
	w, err := os.ReadFile(world)
	if err != nil || string(w) != "mundo-existente" {
		t.Fatalf("mundo existente foi alterado/apagado: %v %q", err, w)
	}
}

func TestTerrariaOpcoesMundoSeedCorrupcao(t *testing.T) {
	dir := t.TempDir()
	inst := &Instance{Dir: dir, Payload: Payload{Name: "Teste", Port: 25565, MaxPlayers: 20,
		WorldSize: 3, WorldSeed: "123456789", WorldEvil: 1, WorldDifficulty: 0}}
	inst.syncTerrariaConfig()
	b, _ := os.ReadFile(filepath.Join(dir, "serverconfig.txt"))
	for _, want := range []string{"autocreate=3", "difficulty=0", "seed=3.1.1.0.123456789"} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("config sem %q:\n%s", want, b)
		}
	}
	// Carmesim + Mestre; mal aleatório = semente simples
	if got := terrariaSeedLine(Payload{WorldSize: 3, WorldSeed: "abc", WorldEvil: 2, WorldDifficulty: 2}); got != "3.3.2.0.abc" {
		t.Fatalf("carmesim/mestre: %q", got)
	}
	if got := terrariaSeedLine(Payload{WorldSeed: "abc", WorldEvil: 0}); got != "abc" {
		t.Fatalf("aleatório deveria ser simples: %q", got)
	}
	if got := terrariaSeedLine(Payload{WorldSeed: "1.4.1.999", WorldEvil: 2}); got != "1.4.1.999" {
		t.Fatalf("seed pontuada do dono respeitada: %q", got)
	}
}
