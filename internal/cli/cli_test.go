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

type result struct {
	code           int
	stdout, stderr string
}

func run(t *testing.T, stdin string, args ...string) result {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(context.Background(), args, strings.NewReader(stdin), &out, &errOut)
	return result{code, out.String(), errOut.String()}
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
