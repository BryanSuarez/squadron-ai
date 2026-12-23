package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BryanSuarez/squadron-ai/internal/linear"
)

// loopEnv es una instalación en modo continuo: nadie aprueba nada antes.
func loopEnv(t *testing.T) (prEnv, *linearBoard) {
	t.Helper()
	b := newLinearBoard(t)
	cfg := filepath.Join(t.TempDir(), "squadron.yaml")
	// Las pruebas pueden correr dentro de Claude Code o Codex.
	for _, name := range []string{"CLAUDE_CODE_SESSION_ID", "CLAUDECODE", "CODEX_THREAD_ID", "CODEX_SESSION_ID"} {
		t.Setenv(name, "")
	}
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
	// Nadie aprobó nada, pero otro proveedor tiene que haberlo revisado.
	const summary = "Qué se hizo: un informe."
	if r := e.sq(summary, "linear", "finish", "-task", "1"); r.code == 0 || !strings.Contains(r.stdout, "falta que otro proveedor revise el informe") {
		t.Fatalf("code %d: %s", r.code, r.stdout)
	}
	e.ok("- Responde la pregunta\n- Trae evidencia", "criteria", "set", "-task", "1")
	e.ok(verdict("approve"), "review", "add", "-task", "1", "-by", "codexHub/gpt-6.3-astra")
	if out := e.ok(summary, "linear", "finish", "-task", "1"); out["finished"] != true || out["taskState"] != "done" || b.state != "Finished" {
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
	// Y lo que se aprobó antes de que la devolvieran ya no vale.
	if r := e.sq(summary+" Corregido.", "linear", "finish", "-task", "1"); r.code == 0 || !strings.Contains(r.stdout, "falta que otro proveedor revise") {
		t.Fatalf("code %d: %s", r.code, r.stdout)
	}
}

// verdict es la respuesta de un revisor.
func verdict(v string) string {
	findings := "[]"
	if v != "approve" {
		findings = `[{"severity":"major","file":"src/a.ts","line":3,"message":"no valida el tope"}]`
	}
	return answer(v, findings, `{"n":1,"met":true,"evidence":"prueba A"},{"n":2,"met":true,"evidence":"prueba B"}`)
}

func answer(verdict, findings, criteria string) string {
	return "Revisé.\n```json\n{\"status\":\"ok\",\"summary\":\"falta el tope\",\"verdict\":\"" + verdict + "\",\"findings\":" + findings +
		",\"criteria\":[" + criteria + "]}\n```\n"
}

// Cumplir la tarea es cumplir sus criterios de aceptación, todos, y que lo
// haya comprobado alguien más que quien los escribió.
func TestFinishNeedsEveryAcceptanceCriterion(t *testing.T) {
	e, b := loopEnv(t)
	b.title = "[Spike] X"
	e.ok("", "start", "-ref", "AI-9")
	review := []string{"review", "add", "-task", "1", "-by", "codexHub/gpt-6.3-astra"}
	const summary = "Qué se hizo: x"
	if r := e.sq(verdict("approve"), review...); r.code == 0 || !strings.Contains(r.stderr, "sq criteria set") {
		t.Fatalf("sin criterios no hay contra qué revisar; code %d: %s", r.code, r.stderr)
	}
	out := e.ok("## Criterios\n\n- [ ] Avisa con 7 días\n2. No sale en la demo\n* Tres idiomas\n", "criteria", "set", "-task", "1")
	if out["total"] != float64(3) || out["met"] != float64(0) || out["criteria"].([]any)[0].(map[string]any)["text"] != "Avisa con 7 días" {
		t.Fatalf("out = %v", out)
	}
	for _, c := range []struct{ name, criteria, want string }{
		{"no responde por ninguno", ``, "falta criteria"},
		{"sin evidencia", `{"n":1,"met":true,"evidence":" "}`, "falta evidence"},
		{"uno que no existe", `{"n":9,"met":true,"evidence":"x"}`, "no tiene el criterio 9"},
		{"aprueba con uno sin cumplir", `{"n":1,"met":false,"evidence":"no avisa"}`, "criterio 1 sin cumplir"},
	} {
		if r := e.sq(answer("approve", "[]", c.criteria), review...); r.code == 0 || !strings.Contains(r.stderr, c.want) {
			t.Errorf("%s: code %d: %s", c.name, r.code, r.stderr)
		}
	}
	// Aprobó, pero no dijo nada del tercero: no alcanza.
	e.ok(answer("approve", "[]", `{"n":1,"met":true,"evidence":"a"},{"n":2,"met":true,"evidence":"b"}`), review...)
	if r := e.sq(summary, "linear", "finish", "-task", "1"); r.code == 0 || !strings.Contains(r.stdout, "criterio 3 sin comprobar") || strings.Contains(r.stdout, "criterio 1") {
		t.Fatalf("code %d: %s", r.code, r.stdout)
	}
	e.ok(answer("approve", "[]", `{"n":1,"met":true,"evidence":"a"},{"n":2,"met":true,"evidence":"b"},{"n":3,"met":true,"evidence":"c"}`), review...)
	if out := e.ok("", "criteria", "show", "-task", "1"); out["met"] != float64(3) {
		t.Fatalf("out = %v", out)
	}
	e.ok(summary, "linear", "finish", "-task", "1")
	if posts := b.posts(); len(posts) != 1 || !strings.Contains(posts[0], "- ✅ No sale en la demo") {
		t.Fatalf("QA ve cada criterio: %v", posts)
	}
}

// La revisión vale para el commit que se leyó, y la hace otra casa.
func TestFinishNeedsTheOtherProviderOnThisCommit(t *testing.T) {
	e, b := loopEnv(t)
	e.ok("", "start", "-ref", "AI-9")
	e.ok("A\nB", "criteria", "set", "-task", "1")
	const summary = "Qué se hizo: x\nCómo probarlo: y\nDónde probarlo: z"
	finish := []string{"linear", "finish", "-task", "1", "-pr", "acme/app#42"}
	review := func(by, sha string) []string {
		return []string{"review", "add", "-task", "1", "-pr", "acme/app#42", "-sha", sha, "-by", by}
	}
	blocked := func(why string) {
		t.Helper()
		if r := e.sq(summary, finish...); r.code == 0 || !strings.Contains(r.stdout, why) {
			t.Fatalf("se esperaba %q; code %d: %s", why, r.code, r.stdout)
		}
	}
	e.gh.sha = "aaaaaaaa1"
	blocked("falta que otro proveedor revise acme/app#42")

	for _, c := range []struct {
		name, stdin, want string
		args              []string
	}{
		{"se revisa a sí mismo", verdict("approve"), "misma casa", review("claudeHub/claude-opus-5-6", "aaaaaaaa1")},
		{"leyó otro commit", verdict("approve"), "hay que revisar el nuevo", review("codexHub/gpt-6.3-astra", "bbbbbbbb")},
		{"no dice el commit", verdict("approve"), "-sha", review("codexHub/gpt-6.3-astra", "")},
		{"respuesta sin veredicto", "Todo bien", "no es válida", review("codexHub/gpt-6.3-astra", "aaaaaaaa1")},
	} {
		if r := e.sq(c.stdin, c.args...); r.code == 0 || !strings.Contains(r.stderr, c.want) {
			t.Errorf("%s: code %d: %s", c.name, r.code, r.stderr)
		}
	}

	e.ok(verdict("request_changes"), review("codexHub/gpt-6.3-astra", "aaaaaaaa1")...)
	blocked("pidió cambios")
	e.gh.sha = "cccccccc2" // se corrige: el commit nuevo necesita su propia revisión
	blocked("en su commit ccccccc")
	if out := e.ok(verdict("approve"), review("codexHub/gpt-6.3-astra", "cccccccc")...); out["round"] != float64(2) {
		t.Fatalf("out = %v", out)
	}
	if out := e.ok(summary, finish...); out["finished"] != true || b.state != "Finished" {
		t.Fatalf("out = %v", out)
	}
}

// El comentario de avance es uno solo y dice en qué paso va.
func TestProgressIsOneLiveComment(t *testing.T) {
	e, b := loopEnv(t)
	e.ok("", "start", "-ref", "AI-9")
	for _, c := range []struct{ step, note, want string }{
		{"contrast", "coinciden en los repos", "paso 2 de 5"},
		{"build", "", "- ✅ Contrastar con otro modelo · menos de 1 min — coinciden en los repos"},
		{"test", "", "- ▶️ **Construir y probar**"}, // el nombre anterior sigue valiendo
		{"review", "", "paso 4 de 5"},
		{"build", "", "paso 3 de 5"}, // el revisor pidió cambios: se vuelve a construir
	} {
		e.ok("", "progress", "-task", "1", "-step", c.step, "-note", c.note)
		if len(b.comments) != 1 || !strings.Contains(b.live(), c.want) {
			t.Fatalf("%s: se esperaba %q en\n%s", c.step, c.want, b.live())
		}
	}
	if r := e.sq("", "progress", "-task", "1", "-step", "write"); r.code != 2 || !strings.Contains(r.stderr, "understand, contrast, build") {
		t.Fatalf("un paso de informe no va en código; code %d: %s", r.code, r.stderr)
	}
	// Linear caído no frena el trabajo.
	linearEndpoint = "http://127.0.0.1:1"
	if out := e.ok("", "progress", "-task", "1", "-step", "build"); !strings.Contains(out["warning"].(string), "no se publicó el avance") {
		t.Fatalf("out = %v", out)
	}
}

// El segundo análisis corre a la vez que lo demás: ni aparece como omitido
// mientras corre, ni devuelve la tarea al paso 2 cuando llega.
func TestContrastRunsAlongside(t *testing.T) {
	e, b := loopEnv(t)
	e.ok("", "start", "-ref", "AI-9")
	e.ok("A\nB", "criteria", "set", "-task", "1")
	out := e.ok("", "brief", "-task", "1", "-for", "contrast")
	d := out["delegate"].(map[string]any)
	target := d["target"].(map[string]any)
	if target["providerInstanceId"] != "codexHub" && target["providerInstanceId"] != "codex" {
		t.Fatalf("lo hace otra casa: %v", target)
	}
	if target["options"].(map[string]any)["reasoningEffort"] == nil || !strings.Contains(d["task"].(string), out["briefPath"].(string)) {
		t.Fatalf("delegate = %v", d)
	}
	e.ok("", "progress", "-task", "1", "-step", "build")
	if live := b.live(); !strings.Contains(live, "paso 3 de 5") || !strings.Contains(live, "- 🔄 Contrastar con otro modelo · a la vez") {
		t.Fatalf("mientras corre:\n%s", live)
	}
	e.ok("", "progress", "-task", "1", "-step", "contrast", "-note", "coinciden")
	if live := b.live(); !strings.Contains(live, "paso 3 de 5") || !strings.Contains(live, "- ✅ Contrastar con otro modelo — coinciden") {
		t.Fatalf("al llegar:\n%s", live)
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

// Una duda se pregunta en el hilo del harness; en Linear solo se ve que espera.
func TestWaitingIsVisibleWithoutAskingInLinear(t *testing.T) {
	e, b := loopEnv(t)
	e.ok("", "start", "-ref", "AI-9")
	out := e.ok("", "progress", "-task", "1", "-step", "waiting")
	if !strings.Contains(out["next"].(string), "en este hilo") || len(b.posts()) != 0 || b.state != "In Progress" ||
		!strings.Contains(b.live(), "espera una respuesta") || !strings.Contains(b.live(), "T3 Code") {
		t.Fatalf("out = %v, tablero = %+v", out, b)
	}
	e.ok("", "progress", "-task", "1", "-step", "build")
	if strings.Contains(b.live(), "espera una respuesta") || !strings.Contains(b.live(), "paso 3 de 5") {
		t.Fatalf("al responder sigue: %s", b.live())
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
	e.gh.sha = "aaaaaaaa1"
	e.ok("A\nB", "criteria", "set", "-task", "1")
	e.ok(verdict("approve"), "review", "add", "-task", "1", "-pr", "acme/app#42", "-sha", "aaaaaaaa1", "-by", "codexHub/gpt-6.3-astra")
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

// Cambiar un criterio es pedir otra cosa: lo aprobado antes no la comprobó.
func TestChangingTheCriteriaVoidsTheReview(t *testing.T) {
	e, b := loopEnv(t)
	b.title = "[Spike] X"
	e.ok("", "start", "-ref", "AI-9")
	e.ok("A\nB", "criteria", "set", "-task", "1")
	e.ok(verdict("approve"), "review", "add", "-task", "1", "-by", "codexHub/gpt-6.3-astra")
	if out := e.ok("- A\n- B", "criteria", "set", "-task", "1"); out["met"] != float64(2) {
		t.Fatalf("repetir la misma lista no cambia nada: %v", out)
	}
	if out := e.ok("A\nB, pero otra cosa", "criteria", "set", "-task", "1"); out["met"] != float64(0) {
		t.Fatalf("out = %v", out)
	}
	if r := e.sq("Qué se hizo: x", "linear", "finish", "-task", "1"); r.code == 0 || !strings.Contains(r.stdout, "falta que otro proveedor revise") {
		t.Fatalf("code %d: %s", r.code, r.stdout)
	}
}

// Que una persona haya mergeado no dice que la tarea cumpla lo que pedía.
func TestMergedPRsStillNeedTheCriteria(t *testing.T) {
	e, _ := loopEnv(t)
	e.ok("", "start", "-ref", "AI-9")
	e.gh.state, e.gh.sha = "MERGED", "aaaaaaaa1"
	const summary = "Qué se hizo: x\nCómo probarlo: y\nDónde probarlo: z"
	finish := []string{"linear", "finish", "-task", "1", "-pr", "acme/app#42"}
	if r := e.sq(summary, finish...); r.code == 0 || !strings.Contains(r.stdout, "no tiene criterios de aceptación") {
		t.Fatalf("code %d: %s", r.code, r.stdout)
	}
	e.ok("A\nB", "criteria", "set", "-task", "1")
	e.ok(verdict("approve"), "review", "add", "-task", "1", "-pr", "acme/app#42", "-sha", "aaaaaaaa1", "-by", "codexHub/gpt-6.3-astra")
	if out := e.ok(summary, finish...); out["taskState"] != "done" {
		t.Fatalf("out = %v", out)
	}
}

// Cuenta quien escribió de verdad, no el primer modelo de la configuración.
func TestTheReviewerIsNotWhoeverActuallyWrote(t *testing.T) {
	for _, c := range []struct {
		name, by, env string
		reviewer      string
		ok            bool
	}{
		{"se supone el perfil code", "", "", "codexHub/gpt-6.3-astra", true},
		{"la tomó Codex", "codexHub/gpt-6.3-astra", "", "codexHub/gpt-6.2-sol", false},
		{"la tomó Codex y revisa Claude", "codexHub/gpt-6.3-astra", "", "claudeHub/claude-opus-5-6", true},
		{"corre dentro de Codex", "", "CODEX_THREAD_ID", "codexHub/gpt-6.3-astra", false},
		{"corre dentro de Claude", "", "CLAUDE_CODE_SESSION_ID", "claudeHub/claude-opus-5-6", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, b := loopEnv(t)
			b.title = "[Spike] X"
			if c.env != "" {
				t.Setenv(c.env, "x")
			}
			e.ok("", "start", "-ref", "AI-9", "-by", c.by)
			e.ok("A\nB", "criteria", "set", "-task", "1")
			r := e.sq(verdict("approve"), "review", "add", "-task", "1", "-by", c.reviewer)
			if (r.code == 0) != c.ok || (!c.ok && !strings.Contains(r.stderr, "misma casa")) {
				t.Fatalf("code %d: %s", r.code, r.stderr)
			}
		})
	}
}
