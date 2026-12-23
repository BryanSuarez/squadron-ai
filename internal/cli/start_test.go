package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BryanSuarez/squadron-ai/internal/config"
	"github.com/BryanSuarez/squadron-ai/internal/linear"
)

// loopEnv es una instalación en modo continuo: nadie aprueba nada antes.
func loopEnv(t *testing.T) (prEnv, *linearBoard) {
	t.Helper()
	b := newLinearBoard(t)
	cfg := filepath.Join(t.TempDir(), "squadron.yaml")
	yaml := "version: 1\nlinear:\n  comments: auto\nrepos:\n  dirs: [" + t.TempDir() + "]\ntask_types:\n"
	for _, typ := range []string{"report", "code", "bug"} {
		yaml += "  " + typ + ":\n    autonomy: 3\n"
	}
	if err := os.WriteFile(cfg, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db"), cfg: cfg}, b
}

// De la tarea al cierre sin una sola aprobación.
func TestStartToFinishWithoutTheHuman(t *testing.T) {
	e, b := loopEnv(t)
	b.title = "[Spike] Medir algo"
	out := e.ok("", "start", "-ref", "AI-9")
	tk := out["task"].(map[string]any)
	if out["start"] != true || out["resumed"] != false || out["writesCode"] != false || tk["type"] != "report" || tk["state"] != "analyzing" ||
		len(out["gates"].([]any)) != 0 || len(out["reviewers"].([]any)) == 0 {
		t.Fatalf("start = %v", out)
	}
	if out := e.ok("Qué se hizo: un informe.", "linear", "finish", "-task", "1"); out["finished"] != true || out["taskState"] != "done" || b.state != "Finished" {
		t.Fatalf("finish = %v", out)
	}
	// El webhook puede repetirse: una tarea terminada no arranca otra vez.
	if out := e.ok("", "start", "-ref", "AI-9"); out["start"] != false || !strings.Contains(out["why"].(string), "Finished") {
		t.Fatalf("out = %v", out)
	}
	// QA la devuelve a En curso: es la misma tarea y se retoma.
	b.state = "In Progress"
	if out := e.ok("", "start", "-ref", "AI-9"); out["start"] != true || out["resumed"] != true || out["task"].(map[string]any)["state"] != "analyzing" {
		t.Fatalf("out = %v", out)
	}
}

func TestStartOnlyTakesYourTasks(t *testing.T) {
	e, b := loopEnv(t)
	b.mine = false
	if out := e.ok("", "start", "-ref", "AI-9"); out["start"] != false || !strings.Contains(out["why"].(string), "no está asignada a ti") {
		t.Fatalf("out = %v", out)
	}
	if r := run(t, "", "task", "list", "-all", "-db", e.db); strings.Contains(r.stdout, "AI-9") {
		t.Fatalf("una tarea ajena ni se registra: %s", r.stdout)
	}
}

// Desplegar sigue siendo decisión de una persona aun en modo continuo.
func TestContinuousModeKeepsTheDeployGate(t *testing.T) {
	e, _ := loopEnv(t)
	out := e.ok("", "start", "-ref", "AI-9")
	if gates := out["gates"].([]any); out["writesCode"] != true || len(gates) != 1 || gates[0] != "deploy" {
		t.Fatalf("out = %v", out)
	}
	if r := e.sq("", "delegate", "-role", "release-manager", "-task", "1", "-catalog", "../models/testdata/capabilities.json"); r.code == 0 {
		t.Fatal("release-manager no trabaja sin la compuerta deploy")
	}
	if r := e.sq("", "repo", "prepare", "-task", "1", "-repo", "no-existe"); r.code == 0 || !strings.Contains(r.stderr, "repos.dirs") {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
}

// Una duda no deja a nadie esperando: queda en Linear y la tarea se retoma
// cuando vuelve a estar en curso.
func TestLinearAskParksTheTask(t *testing.T) {
	e, b := loopEnv(t)
	e.ok("", "start", "-ref", "AI-9")
	out := e.ok("¿A o B? Recomiendo A.", "linear", "ask", "-task", "1")
	if out["asked"] != true || b.state != "Blocked" || len(b.comments) != 1 {
		t.Fatalf("out = %v, tablero = %+v", out, b)
	}
	for _, body := range b.comments {
		if !strings.Contains(body, "¿A o B? Recomiendo A.") || !strings.Contains(body, "se retoma sola") {
			t.Fatalf("comentario = %s", body)
		}
	}
	if out := e.ok("", "start", "-ref", "AI-9"); out["start"] != false || !strings.Contains(out["why"].(string), "bloqueada") {
		t.Fatalf("out = %v", out)
	}
	b.state = "In Progress"
	if out := e.ok("", "start", "-ref", "AI-9"); out["start"] != true || out["resumed"] != true {
		t.Fatalf("out = %v", out)
	}
	if r := e.sq("", "linear", "ask", "-task", "1"); r.code == 0 {
		t.Fatal("una pregunta vacía no se publica")
	}
}

func TestIgnoredChecksDoNotBlock(t *testing.T) {
	e, b := loopEnv(t)
	data, _ := os.ReadFile(e.cfg)
	os.WriteFile(e.cfg, []byte(strings.Replace(string(data), "repos:\n", "repos:\n  ignored_checks: [CircleCI Pipeline]\n", 1)), 0o600)
	e.ok("", "start", "-ref", "AI-9")
	const summary = "Qué se hizo: x\nCómo probarlo: y\nDónde probarlo: z"
	args := []string{"linear", "finish", "-task", "1", "-pr", "acme/app#42"}
	e.gh.checks += `,{"name":"build","status":"COMPLETED","conclusion":"FAILURE"}`
	if r := e.sq(summary, args...); r.code == 0 || !strings.Contains(r.stdout, "checks en rojo: build") {
		t.Fatalf("un check propio en rojo sí frena; code %d: %s", r.code, r.stdout)
	}
	e.gh.checks = strings.Replace(e.gh.checks, `"name":"build"`, `"name":"CircleCI Pipeline"`, 1)
	if out := e.ok(summary, args...); out["finished"] != true || out["taskState"] != "pr_open" || b.state != "Finished" {
		t.Fatalf("out = %v", out)
	}
}

func TestGuessType(t *testing.T) {
	for title, want := range map[string]string{
		"[Copilot Agent] [Spike] Medir la retención":    "report",
		"[Spike] Investigar el bug de sesiones":         "report", // la etiqueta manda
		"Investigación de costos":                       "report",
		"[Bug] - Error en calificación":                 "bug",
		"[Copilot Agent] [Front] Empty states de demos": "code",
	} {
		if got := guessType(linear.Issue{Title: title}); got != want {
			t.Errorf("%q: %q, se esperaba %q", title, got, want)
		}
	}
	if got := guessType(linear.Issue{Title: "Falla al entrar", Labels: []string{"Bug"}}); got != "bug" {
		t.Errorf("la etiqueta de Linear también cuenta: %q", got)
	}
}

// Una tarea bloqueada no se retoma esté donde esté su columna en el tablero.
func TestBlockedTasksWaitWhereverTheColumnIs(t *testing.T) {
	c := &config.Config{Linear: config.Linear{FinishedState: "Finished", BlockedState: "Blocked"}}
	for _, position := range []float64{1, 9} {
		blocked := linear.State{ID: "b", Name: "Blocked", Type: "started", Position: position}
		target := linear.Target{Identifier: "AI-9", Mine: true, State: blocked,
			States: []linear.State{blocked, {ID: "f", Name: "Finished", Type: "started", Position: 5}}}
		if why := cannotStart(c, target); !strings.Contains(why, "bloqueada") {
			t.Errorf("columna en %v: %q", position, why)
		}
	}
}
