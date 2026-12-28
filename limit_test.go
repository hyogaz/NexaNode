package main

import (
	"fmt"
	"strings"
	"testing"
)

// Limite de 5 servidores por máquina: o 6º é recusado com erro claro em
// pt-BR; servidor já conhecido nunca é recusado; env não sobe o teto.
func TestLimiteCincoServidores(t *testing.T) {
	instMu.Lock()
	saved := instances
	instances = map[string]*Instance{}
	instMu.Unlock()
	defer func() {
		instMu.Lock()
		instances = saved
		instMu.Unlock()
	}()
	t.Setenv("NEXANODE_MAX_SERVERS", "")

	for i := 1; i <= MaxServersPerMachine; i++ {
		id := fmt.Sprintf("srv-%d", i)
		if err := checkServerLimit(id); err != nil {
			t.Fatalf("servidor %d de %d recusado: %v", i, MaxServersPerMachine, err)
		}
		instMu.Lock()
		instances[id] = &Instance{ID: id}
		instMu.Unlock()
	}
	err := checkServerLimit("srv-6")
	if err == nil {
		t.Fatal("6º servidor deveria ser recusado")
	}
	if !strings.Contains(err.Error(), "limite de 5 servidores por máquina atingido") {
		t.Fatalf("erro sem mensagem clara em pt-BR: %v", err)
	}
	// já conhecido: start/restart do mesmo servidor passa
	if err := checkServerLimit("srv-1"); err != nil {
		t.Fatalf("servidor existente recusado: %v", err)
	}
	// env tentando subir o teto é ignorado; baixar funciona
	t.Setenv("NEXANODE_MAX_SERVERS", "99")
	if maxServers() != MaxServersPerMachine {
		t.Fatalf("env subiu o teto para %d", maxServers())
	}
	t.Setenv("NEXANODE_MAX_SERVERS", "2")
	if maxServers() != 2 {
		t.Fatalf("env deveria baixar o teto, veio %d", maxServers())
	}
}
