package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// taskTree deja una copia de trabajo de AI-9 con un commit propio.
func taskTree(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SQUADRON_HOME", "")
	origin, clone := filepath.Join(home, "origin.git"), filepath.Join(home, "app")
	gitIn(t, home, "init", "-q", "--bare", "-b", "main", origin)
	gitIn(t, home, "clone", "-q", origin, clone)
	write := func(dir, name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(clone, "a.txt", "uno\n")
	write(clone, "uv.lock", "v1\n")
	gitIn(t, clone, "add", ".")
	gitIn(t, clone, "commit", "-qm", "base")
	gitIn(t, clone, "push", "-q", "origin", "HEAD:main")
	gitIn(t, clone, "fetch", "-q")
	gitIn(t, clone, "remote", "set-head", "origin", "main")
	gitIn(t, clone, "config", "remote.origin.url", "https://github.com/acme/app.git")
	tree := filepath.Join(home, ".squadron", "worktrees", "AI-9", "app")
	gitIn(t, clone, "worktree", "add", "-q", "--no-track", "-b", "feature/ai-9-x", tree, "origin/main")
	write(tree, "a.txt", "dos\n")
	write(tree, "uv.lock", "LOCK-NUEVO\n")
	gitIn(t, tree, "commit", "-qam", "cambio")
	return tree
}

// Todo lo que el revisor necesita va en un solo archivo: los criterios, los
// cambios y el formato de respuesta. Lo que no sirve, como el lockfile, no.
func TestReviewBriefIsComplete(t *testing.T) {
	e, b := loopEnv(t)
	tree := taskTree(t)
	e.ok("", "start", "-ref", "AI-9")
	if r := e.sq("", "brief", "-task", "1", "-for", "review"); r.code == 0 || !strings.Contains(r.stderr, "sq criteria set") {
		t.Fatalf("sin criterios no hay qué comprobar; code %d: %s", r.code, r.stderr)
	}
	e.ok("Dice dos\nNo rompe nada", "criteria", "set", "-task", "1")
	out := e.ok("Corrí las pruebas: 3 pasan.", "brief", "-task", "1", "-for", "review", "-note", "-")
	data, err := os.ReadFile(out["briefPath"].(string))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	commit := out["commits"].([]any)[0].(map[string]any)
	for _, want := range []string{"1. Dice dos", "2. No rompe nada", "acme/app", tree, commit["sha"].(string), "-uno", "+dos", "uv.lock", "3 pasan", `"status": "ok"`, "request_changes"} {
		if !strings.Contains(text, want) {
			t.Errorf("falta %q en\n%s", want, text)
		}
	}
	if strings.Contains(text, "LOCK-NUEVO") {
		t.Error("el contenido del lockfile no va en el encargo")
	}
	if !strings.Contains(b.live(), "- ▶️ **Revisión de otro modelo**") {
		t.Errorf("pedir la revisión ya dice el paso:\n%s", b.live())
	}

	// Lo que no está en un commit, el revisor no lo aprueba sin querer.
	if err := os.WriteFile(filepath.Join(tree, "a.txt"), []byte("tres\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := e.sq("", "brief", "-task", "1", "-for", "review"); r.code == 0 || !strings.Contains(r.stderr, "sin commit") {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	gitIn(t, tree, "commit", "-qam", "corrige")

	// Nunca en la rama principal.
	gitIn(t, tree, "branch", "-m", "master")
	if r := e.sq("", "brief", "-task", "1", "-for", "review"); r.code == 0 || !strings.Contains(r.stderr, "rama principal") {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	gitIn(t, tree, "branch", "-m", "feature/ai-9-x")

	// La segunda ronda sabe qué pidió la primera.
	sha := commit["sha"].(string)
	e.gh.sha = sha
	e.ok(verdict("request_changes"), "review", "add", "-task", "1", "-pr", "acme/app#42", "-sha", sha, "-by", "codexHub/gpt-6.3-astra")
	out = e.ok("", "brief", "-task", "1", "-for", "review")
	data, _ = os.ReadFile(out["briefPath"].(string))
	if !strings.Contains(string(data), "no valida el tope") || !strings.Contains(string(data), "+tres") {
		t.Fatalf("segunda ronda:\n%s", data)
	}
}

func TestReviewBriefNeedsSomethingToReview(t *testing.T) {
	e, _ := loopEnv(t)
	t.Setenv("HOME", t.TempDir())
	e.ok("", "start", "-ref", "AI-9")
	e.ok("A", "criteria", "set", "-task", "1")
	if r := e.sq("", "brief", "-task", "1", "-for", "review"); r.code == 0 || !strings.Contains(r.stderr, "-report") {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	report := filepath.Join(t.TempDir(), "AI-9.md")
	if err := os.WriteFile(report, []byte("La respuesta es 42."), 0o600); err != nil {
		t.Fatal(err)
	}
	out := e.ok("", "brief", "-task", "1", "-for", "review", "-report", report)
	if data, _ := os.ReadFile(out["briefPath"].(string)); !strings.Contains(string(data), "La respuesta es 42.") {
		t.Fatalf("falta el informe:\n%s", data)
	}
	if r := e.sq("", "brief", "-task", "1", "-for", "otra"); r.code != 2 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
}

// El perfil cross deja afinar quién revisa el trabajo propio sin tocar la
// revisión de los PRs del equipo; sin él vale review.
func TestCrossProfile(t *testing.T) {
	e, _ := loopEnv(t)
	t.Setenv("HOME", t.TempDir())
	data, _ := os.ReadFile(e.cfg)
	os.WriteFile(e.cfg, append(data, []byte("profiles:\n  cross: [claudeHub/claude-opus-5-6@low, codexHub/gpt-6.3-astra@medium]\n")...), 0o600)
	e.ok("", "start", "-ref", "AI-9", "-by", "claudeHub/claude-opus-5-5")
	e.ok("A", "criteria", "set", "-task", "1")
	out := e.ok("", "brief", "-task", "1", "-for", "contrast")
	target := out["delegate"].(map[string]any)["target"].(map[string]any)
	if out["by"] != "codexHub/gpt-6.3-astra" || target["options"].(map[string]any)["reasoningEffort"] != "medium" {
		t.Fatalf("out = %v", out)
	}
}
