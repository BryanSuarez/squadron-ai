package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type cmdResult struct {
	code           int
	stdout, stderr string
}

func run(t *testing.T, stdin string, args ...string) cmdResult {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(context.Background(), args, strings.NewReader(stdin), &out, &errOut)
	return cmdResult{code, out.String(), errOut.String()}
}

const exampleConfig = "../../squadron.example.yaml"

func TestExampleConfigIsValid(t *testing.T) {
	r := run(t, "", "config", "validate", "-config", exampleConfig)
	if r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
}

func TestModelsResolve(t *testing.T) {
	catalog, err := os.ReadFile("../models/testdata/capabilities.json")
	if err != nil {
		t.Fatal(err)
	}
	r := run(t, string(catalog), "models", "resolve", "-config", exampleConfig, "-role", "reviewer", "-avoid", "codex")
	if r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	var got struct {
		Target struct {
			ProviderInstanceID string `json:"providerInstanceId"`
			Model              string `json:"model"`
		} `json:"target"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatal(err)
	}
	if got.Target.ProviderInstanceID != "claudeAgent" {
		t.Fatalf("el revisor cruzado debió evitar a codex: %s", r.stdout)
	}

	// Un rol de revisión cruzada sin -avoid es un error de uso.
	if r := run(t, string(catalog), "models", "resolve", "-config", exampleConfig, "-role", "reviewer"); r.code != 2 {
		t.Fatalf("code = %d, want 2", r.code)
	}
}

func TestTaskLifecycleThroughCLI(t *testing.T) {
	db := filepath.Join(t.TempDir(), "sq.db")
	steps := [][]string{
		{"task", "add", "-db", db, "-kind", "pr-review", "-ref", "BryanSuarez/app#7", "-title", "Arreglar login"},
		{"task", "move", "-db", db, "-id", "1", "-to", "reviewing"},
		{"step", "add", "-db", db, "-task", "1", "-role", "team-pr-reviewer", "-provider", "codex", "-model", "gpt-6.2-sol", "-status", "ok", "-cost", "6.5"},
	}
	for _, args := range steps {
		if r := run(t, "", args...); r.code != 0 {
			t.Fatalf("%v: code %d: %s", args, r.code, r.stderr)
		}
	}

	// El gasto de la tarea supera el tope del ejemplo (US$5): hay que escalar.
	r := run(t, "", "policy", "check", "-config", exampleConfig, "-db", db, "-task", "1",
		"-action", "merge", "-issue", "AI-1", "-files", "src/a.go,db/migrations/002.sql", "-lines", "40")
	if r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	for _, want := range []string{`"escalate": true`, "db/migrations/002.sql", "US$6.50"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("falta %q en %s", want, r.stdout)
		}
	}

	if r := run(t, "", "task", "move", "-db", db, "-id", "1", "-to", "deploying"); r.code != 1 || !strings.Contains(r.stderr, "no se puede pasar") {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{"volar"},
		{"task", "add", "-kind", "issue"},
		{"policy", "check", "-action", "borrar"},
	} {
		if r := run(t, "", args...); r.code != 2 {
			t.Errorf("%v: code = %d, want 2 (%s)", args, r.code, r.stderr)
		}
	}
	if r := run(t, ""); r.code != 0 || !strings.Contains(r.stdout, "SquadronAI") {
		t.Fatalf("sin argumentos debe mostrar la ayuda: %+v", r)
	}
}

func TestDelegateBuildsTheWholePayload(t *testing.T) {
	db := filepath.Join(t.TempDir(), "sq.db")
	catalog := "../models/testdata/capabilities.json"
	if r := run(t, "", "task", "add", "-db", db, "-kind", "issue", "-ref", "AI-77", "-title", "Exportar reporte", "-repo", "evnestjs"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	r := run(t, "Usa el servicio de reportes existente.", "delegate", "-config", exampleConfig, "-db", db,
		"-role", "developer", "-task", "1", "-catalog", catalog, "-context", "-")
	if r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	var got struct {
		Delegate struct {
			Title, Role, Isolation, Task string
			Target                       struct{ ProviderInstanceID string }
		}
	}
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatal(err)
	}
	d := got.Delegate
	if d.Title != "sq · developer · AI-77" || d.Role != "implementation" || d.Isolation != "worktree" || d.Target.ProviderInstanceID != "codex" {
		t.Fatalf("payload = %+v", d)
	}
	for _, want := range []string{"Usa el servicio de reportes existente.", "- Referencia: AI-77", "## Formato de tu respuesta"} {
		if !strings.Contains(d.Task, want) {
			t.Errorf("falta %q en el encargo", want)
		}
	}

	// linear-ops requiere linear, que solo tiene codex.
	r = run(t, "Lee la tarea AI-77 completa.", "delegate", "-config", exampleConfig, "-role", "linear-ops", "-catalog", catalog, "-context", "-")
	if r.code != 0 || !strings.Contains(r.stdout, `"providerInstanceId": "codex"`) {
		t.Fatalf("code %d: %s %s", r.code, r.stdout, r.stderr)
	}
}

func TestResultCheck(t *testing.T) {
	plan := "Este es mi plan.\n```json\n" + `{"status":"ok","summary":"plan","plan":{"size":"M","subtasks":[
		{"id":"api","role":"developer","title":"API"},
		{"id":"ui","role":"developer","title":"UI"},
		{"id":"qa","role":"browser-qa","title":"QA","dependsOn":["api","ui"]}]}}` + "\n```"
	r := run(t, plan, "result", "check", "-config", exampleConfig, "-role", "planner")
	if r.code != 0 || !strings.Contains(r.stdout, `"waves"`) {
		t.Fatalf("code %d: %s %s", r.code, r.stdout, r.stderr)
	}

	r = run(t, "Listo, todo funciona.", "result", "check", "-config", exampleConfig, "-role", "developer")
	if r.code != 1 || !strings.Contains(r.stdout, `"valid": false`) || r.stderr != "" {
		t.Fatalf("code %d: %s %s", r.code, r.stdout, r.stderr)
	}
}

func TestSkillsInstallRespectsForeignFolders(t *testing.T) {
	claude, codex := t.TempDir(), t.TempDir()
	r := run(t, "", "skills", "install", "-claude-dir", claude, "-codex-dir", codex)
	if r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	for _, dir := range []string{claude, codex} {
		if _, err := os.Stat(filepath.Join(dir, "squadron-tech-lead", "SKILL.md")); err != nil {
			t.Fatal(err)
		}
	}
	// Reinstalar sobre lo propio funciona.
	if r := run(t, "", "skills", "install", "-claude-dir", claude, "-codex-dir", ""); r.code != 0 {
		t.Fatalf("reinstalar: %s", r.stderr)
	}
	// Una carpeta ajena con el mismo nombre no se pisa sin -force.
	foreign := t.TempDir()
	if err := os.MkdirAll(filepath.Join(foreign, "preparar-pr"), 0o755); err != nil {
		t.Fatal(err)
	}
	if r := run(t, "", "skills", "install", "-claude-dir", foreign, "-codex-dir", ""); r.code != 1 || !strings.Contains(r.stderr, "-force") {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
}
