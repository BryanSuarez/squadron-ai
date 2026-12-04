package config

import (
	"strings"
	"testing"
)

const valid = `
version: 1
profiles:
  reasoning-high: [claudeAgent/claude-opus-5-5@xhigh, codex/gpt-6.2-sol@xhigh]
roles:
  tech-lead:
    description: Orquesta la squad.
    profile: reasoning-high
    kind: general
policy:
  plan_approval_sizes: [L, XL]
`

func TestParseValid(t *testing.T) {
	c, err := Parse([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	role, candidates, err := c.Role("tech-lead")
	if err != nil {
		t.Fatal(err)
	}
	if role.Kind != "general" || len(candidates) != 2 {
		t.Fatalf("rol = %+v, candidatos = %v", role, candidates)
	}
	if _, _, err := c.Role("pirata"); err == nil {
		t.Fatal("se esperaba error por rol inexistente")
	}
}

func TestParseReportsEveryProblem(t *testing.T) {
	bad := `
version: 2
profiles:
  vacio: []
  roto: [sin-proveedor]
roles:
  dev:
    profile: no-existe
    kind: programar
policy:
  plan_approval_sizes: [GIGANTE]
`
	_, err := Parse([]byte(bad))
	if err == nil {
		t.Fatal("se esperaba error")
	}
	for _, want := range []string{"version 2", `perfil "vacio"`, `perfil "roto"`, `"no-existe" no existe`, `kind "programar"`, "GIGANTE"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("falta %q en:\n%v", want, err)
		}
	}
}

func TestParseRejectsUnknownFields(t *testing.T) {
	_, err := Parse([]byte(valid + "  max_changd_lines: 10\n"))
	if err == nil || !strings.Contains(err.Error(), "max_changd_lines") {
		t.Fatalf("se esperaba error por campo desconocido, got %v", err)
	}
}

func TestRequiredToolMustBeOffered(t *testing.T) {
	cfg := `
version: 1
profiles:
  fast: [codex/gpt-6.2-astra@low]
roles:
  linear-ops:
    profile: fast
    kind: general
    requires: [linear]
`
	if _, err := Parse([]byte(cfg)); err == nil || !strings.Contains(err.Error(), `tiene "linear"`) {
		t.Fatalf("se esperaba error por herramienta sin proveedor, got %v", err)
	}
	if _, err := Parse([]byte(cfg + "provider_tools:\n  codex: [linear]\n")); err != nil {
		t.Fatal(err)
	}
}
