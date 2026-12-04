package brief

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	squadron "github.com/BryanSuarez/squadron-ai"
	"github.com/BryanSuarez/squadron-ai/internal/config"
	"github.com/BryanSuarez/squadron-ai/internal/store"
)

func TestEveryRoleOfTheExampleHasPromptAndContract(t *testing.T) {
	cfg, err := config.Load("../../squadron.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	lib := Library{Files: squadron.Files}
	for name, role := range cfg.Roles {
		got, err := lib.Compose(Input{RoleName: name, Role: role, Context: "Contexto de prueba."})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		for _, want := range []string{"# Rol: " + name, "## Cómo trabajas", "Contexto de prueba.", "## Formato de tu respuesta", "```json"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: falta %q", name, want)
			}
		}
	}
}

func TestComposeIncludesTask(t *testing.T) {
	lib := Library{Files: squadron.Files}
	got, err := lib.Compose(Input{
		RoleName: "developer",
		Role:     config.Role{Description: "Implementa.", Kind: "implementation"},
		Task:     &store.Task{Ref: "AI-123", Title: "Exportar reporte", Repo: "evnestjs"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"- Referencia: AI-123", "- Repositorio: evnestjs", `"changes"`} {
		if !strings.Contains(got, want) {
			t.Errorf("falta %q en:\n%s", want, got)
		}
	}
}

func TestComposeRequiresTaskOrContext(t *testing.T) {
	lib := Library{Files: squadron.Files}
	if _, err := lib.Compose(Input{RoleName: "developer", Role: config.Role{Kind: "implementation"}}); err == nil {
		t.Fatal("se esperaba error sin tarea ni contexto")
	}
}

func TestOverrideWins(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "developer.md"), []byte("## Cómo trabajas\n\nA mi manera."), 0o600); err != nil {
		t.Fatal(err)
	}
	lib := Library{Files: squadron.Files, Overrides: dir}
	got, err := lib.RolePrompt("developer")
	if err != nil || !strings.Contains(got, "A mi manera.") {
		t.Fatalf("got %q, err %v", got, err)
	}
	if got, err := lib.RolePrompt("tester-fantasma"); err == nil {
		t.Fatalf("se esperaba error, got %q", got)
	}
}
