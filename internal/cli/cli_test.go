package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BryanSuarez/squadron-ai/internal/store"
)

type cmdResult struct {
	code           int
	stdout, stderr string
}

// TestMain aísla HOME: ninguna prueba puede leer el ~/.squadron real del
// desarrollador.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "sq-test-home-")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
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
		{"task", "move", "-config", exampleConfig, "-db", db, "-id", "1", "-to", "reviewing"},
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

	if r := run(t, "", "task", "move", "-config", exampleConfig, "-db", db, "-id", "1", "-to", "deploying"); r.code != 1 || !strings.Contains(r.stderr, "no se puede pasar") {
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

func TestDelegationFollowsTheGates(t *testing.T) {
	dir := t.TempDir()
	db, briefs := filepath.Join(dir, "sq.db"), filepath.Join(dir, "briefs")
	catalog := "../models/testdata/capabilities.json"
	sq := func(stdin string, args ...string) cmdResult {
		t.Helper()
		return run(t, stdin, append(args, "-config", exampleConfig, "-db", db)...)
	}
	mustOK := func(r cmdResult) cmdResult {
		t.Helper()
		if r.code != 0 {
			t.Fatalf("code %d: %s", r.code, r.stderr)
		}
		return r
	}
	mustFail := func(r cmdResult, want string) {
		t.Helper()
		if r.code == 0 || !strings.Contains(r.stderr, want) {
			t.Fatalf("se esperaba error con %q; code %d: %s", want, r.code, r.stderr)
		}
	}
	developer := []string{"delegate", "-role", "developer", "-task", "1", "-catalog", catalog, "-brief-dir", briefs, "-context", "-"}

	mustOK(run(t, "", "task", "add", "-db", db, "-kind", "issue", "-ref", "AI-77", "-title", "Exportar reporte", "-repo", "api"))

	// El triaje trabaja sin compuertas; construir no.
	mustOK(sq("Lee la tarea AI-77.", "delegate", "-role", "linear-ops", "-catalog", catalog, "-brief-dir", briefs, "-context", "-"))
	mustFail(sq("x", developer...), "no está clasificada")
	mustOK(sq("", "task", "move", "-id", "1", "-to", "analyzing"))
	mustFail(sq("", "task", "move", "-id", "1", "-to", "planning"), "no está clasificada")

	// Un informe no admite desarrolladores aunque el entendimiento esté aprobado.
	mustOK(sq("", "task", "classify", "-id", "1", "-type", "report", "-note", "es un spike"))
	mustFail(sq("", "gate", "approve", "-task", "1", "-gate", "understanding", "-quote", "ok"), "no está pendiente")
	mustOK(sq("Se pide un informe con datos; no se escribe código.", "gate", "propose", "-task", "1", "-gate", "understanding"))
	mustFail(sq("", "gate", "approve", "-task", "1", "-gate", "understanding"), "faltan -quote")
	mustOK(sq("", "gate", "approve", "-task", "1", "-gate", "understanding", "-quote", "sí, es eso"))
	mustFail(sq("x", developer...), `no trabaja en tareas de tipo "report"`)

	// Reclasificar invalida el entendimiento aprobado.
	mustOK(sq("", "task", "classify", "-id", "1", "-type", "code", "-note", "al final sí hay código"))
	mustFail(sq("x", developer...), "entendimiento")
	mustOK(sq("Se agrega el endpoint de exportación.", "gate", "propose", "-task", "1", "-gate", "understanding"))
	mustOK(sq("", "gate", "approve", "-task", "1", "-gate", "understanding", "-quote", "dale"))
	mustFail(sq("x", developer...), "plan")
	mustOK(sq("Plan: endpoint y pruebas.", "gate", "propose", "-task", "1", "-gate", "plan"))
	mustOK(sq("", "gate", "reject", "-task", "1", "-gate", "plan", "-quote", "falta paginar"))
	mustFail(sq("x", developer...), "plan")
	mustOK(sq("Plan: endpoint paginado y pruebas.", "gate", "propose", "-task", "1", "-gate", "plan"))
	mustOK(sq("", "gate", "approve", "-task", "1", "-gate", "plan", "-quote", "ahora sí"))

	// Con todo aprobado, el encargo va en un archivo y el agente recibe un puntero.
	r := mustOK(sq("Usa el servicio de reportes existente.", developer...))
	var got struct {
		BriefPath string
		Delegate  struct {
			Title, Role, Isolation, Task string
			Target                       struct{ ProviderInstanceID string }
		}
	}
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatal(err)
	}
	d := got.Delegate
	if d.Title != "sq · developer · AI-77" || d.Role != "implementation" || d.Isolation != "worktree" || d.Target.ProviderInstanceID != "claudeAgent" {
		t.Fatalf("payload = %+v", d)
	}
	if !strings.Contains(d.Task, "# Rol: developer · SquadronAI") || !strings.Contains(d.Task, got.BriefPath) || len(d.Task) > 600 {
		t.Fatalf("el puntero debe ser corto y nombrar el archivo: %q", d.Task)
	}
	full, err := os.ReadFile(got.BriefPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Usa el servicio de reportes existente.", "- Referencia: AI-77", "## Formato de tu respuesta"} {
		if !strings.Contains(string(full), want) {
			t.Errorf("falta %q en el encargo", want)
		}
	}

	// -inline mete el encargo completo; -effort cambia el esfuerzo del perfil.
	r = mustOK(sq("x", append(developer, "-inline", "-effort", "high")...))
	if !strings.Contains(r.stdout, "## Formato de tu respuesta") || !strings.Contains(r.stdout, `"value": "high"`) {
		t.Fatalf("inline/effort: %s", r.stdout)
	}

	// El revisor evita solo la familia que escribió el código (developer cayó
	// en Claude), sin que el tech lead se lo diga. Lo que pida de más se suma:
	// evitar también codex no deja a nadie.
	reviewer := []string{"delegate", "-role", "reviewer", "-task", "1", "-catalog", catalog, "-brief-dir", briefs}
	r = mustOK(sq("", reviewer...))
	var rev struct {
		Avoided  []string
		Delegate struct {
			Target struct{ ProviderInstanceID string }
		}
	}
	if err := json.Unmarshal([]byte(r.stdout), &rev); err != nil {
		t.Fatal(err)
	}
	if rev.Delegate.Target.ProviderInstanceID != "codex" || strings.Join(rev.Avoided, ",") != "claudeAgent" {
		t.Fatalf("revisor = %+v", rev)
	}
	mustFail(sq("", append(reviewer, "-avoid", "codex")...), "ningún candidato")

	// Si cada familia escribió una parte, ninguna puede revisar todo junto:
	// sq lo dice y se revisa por partes, cada una con la otra familia.
	// La parte en Codex se registra directo, como la habría registrado sq
	// delegate.
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	dev, err := st.AddDelegation(context.Background(), store.Delegation{TaskID: 1, Role: "developer",
		Provider: "codex", Family: "codex", Model: "gpt-6.2-sol"})
	st.Close()
	if err != nil {
		t.Fatal(err)
	}
	mustFail(sq("", reviewer...), "-reviews")
	r = mustOK(sq("", append(reviewer, "-reviews", fmt.Sprint(dev.ID))...))
	if !strings.Contains(r.stdout, `"providerInstanceId": "claudeAgent"`) {
		t.Fatalf("la parte de Codex la revisa Claude: %s", r.stdout)
	}
	mustFail(sq("", append(reviewer, "-reviews", "9999")...), "no es de developer")

	// El historial de decisiones alimenta la confianza: hubo un rechazo en code.
	r = mustOK(sq("", "trust"))
	if !strings.Contains(r.stdout, `"taskType": "code"`) || !strings.Contains(r.stdout, `"rejections": 1`) {
		t.Fatalf("trust: %s", r.stdout)
	}
	r = mustOK(sq("", "gate", "status", "-task", "1"))
	if !strings.Contains(r.stdout, `"plan": "approved"`) {
		t.Fatalf("status: %s", r.stdout)
	}
}

func TestUsageScanAndReport(t *testing.T) {
	db := filepath.Join(t.TempDir(), "sq.db")
	r := run(t, "", "usage", "scan", "-db", db, "-since", "876000h",
		"-claude-dir", "../usage/testdata/claude", "-codex-dir", "../usage/testdata/codex")
	if r.code != 0 || !strings.Contains(r.stdout, `"agentRuns": 2`) {
		t.Fatalf("code %d: %s %s", r.code, r.stdout, r.stderr)
	}
	r = run(t, "", "usage", "report", "-db", db, "-ref", "AI-611")
	if r.code != 0 || !strings.Contains(r.stdout, `"outputTokens": 588`) {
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

// El tope en tokens frena las delegaciones de la tarea hasta que el humano
// amplía el presupuesto. sq lee los registros de los agentes antes de decidir.
func TestDelegateStopsOverBudget(t *testing.T) {
	dir := t.TempDir()
	db, briefs := filepath.Join(dir, "sq.db"), filepath.Join(dir, "briefs")
	cfg := filepath.Join(dir, "squadron.yaml")
	if err := os.WriteFile(cfg, []byte("version: 1\npolicy:\n  task_budget_tokens: 1000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sq := func(stdin string, args ...string) cmdResult {
		t.Helper()
		return run(t, stdin, append(args, "-config", cfg, "-db", db)...)
	}
	triage := []string{"delegate", "-role", "linear-ops", "-task", "1", "-catalog", "../models/testdata/capabilities.json", "-brief-dir", briefs}

	if r := run(t, "", "task", "add", "-db", db, "-kind", "issue", "-ref", "AI-611", "-title", "Spike"); r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	if r := sq("", "task", "classify", "-id", "1", "-type", "report", "-note", "spike"); r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	if r := sq("", triage...); r.code != 0 {
		t.Fatalf("sin consumo la delegación pasa: %s", r.stderr)
	}

	// Un agente de la tarea gastó 1515 tokens nuevos (y 11000 de caché, que no cuentan).
	logs := filepath.Join(os.Getenv("HOME"), ".claude", "projects", "presupuesto")
	t.Cleanup(func() { os.RemoveAll(logs) })
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../usage/testdata/claude/proj/squad.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logs, "squad.jsonl"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	r := sq("", triage...)
	if r.code == 0 || !strings.Contains(r.stderr, "1515 tokens (tope 1000)") || !strings.Contains(r.stderr, "-gate budget") {
		t.Fatalf("se esperaba el freno por presupuesto; code %d: %s", r.code, r.stderr)
	}
	if r := sq("", "task", "show", "-id", "1"); !strings.Contains(r.stdout, `"tokens": 1515`) || !strings.Contains(r.stdout, "tope 1000") {
		t.Fatalf("task show debe mostrar el gasto y el tope: %s", r.stdout)
	}
	if r := sq("Van 1515 tokens; falta un informe.", "gate", "propose", "-task", "1", "-gate", "budget"); r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	if r := sq("", "gate", "approve", "-task", "1", "-gate", "budget", "-quote", "dale, un tope más"); r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	if r := sq("", triage...); r.code != 0 {
		t.Fatalf("con una ampliación el tope es 2000: %s", r.stderr)
	}
	// Ampliar el presupuesto no es una corrección del trabajo: no mueve la confianza.
	var trust []struct {
		TaskType  string
		Decisions int
	}
	r = sq("", "trust")
	if err := json.Unmarshal([]byte(r.stdout), &trust); err != nil {
		t.Fatalf("%v: %s", err, r.stdout)
	}
	i := slices.IndexFunc(trust, func(x struct {
		TaskType  string
		Decisions int
	}) bool {
		return x.TaskType == "report"
	})
	if i < 0 || trust[i].Decisions != 0 {
		t.Fatalf("la decisión de presupuesto no cuenta para trust: %s", r.stdout)
	}
}

// Sin encargos de los roles que revisa, el revisor no sabe a quién evitar.
func TestReviewerNeedsAuthorsOrAvoid(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "sq.db")
	sq := func(stdin string, args ...string) cmdResult {
		t.Helper()
		return run(t, stdin, append(args, "-config", exampleConfig, "-db", db)...)
	}
	if r := run(t, "", "task", "add", "-db", db, "-kind", "issue", "-ref", "AI-90", "-title", "Informe"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	if r := sq("", "task", "classify", "-id", "1", "-type", "report", "-note", "spike"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	if r := sq("Informe de retención.", "gate", "propose", "-task", "1", "-gate", "understanding"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	if r := sq("", "gate", "approve", "-task", "1", "-gate", "understanding", "-quote", "sí"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	reviewer := []string{"delegate", "-role", "reviewer", "-task", "1", "-catalog", "../models/testdata/capabilities.json", "-brief-dir", filepath.Join(dir, "briefs")}
	if r := sq("", reviewer...); r.code == 0 || !strings.Contains(r.stderr, "ninguno tiene encargos en AI-90") {
		t.Fatalf("se esperaba pedir -avoid; code %d: %s", r.code, r.stderr)
	}
	if r := sq("", append(reviewer, "-avoid", "codex")...); r.code != 0 {
		t.Fatalf("con -avoid explícito sí: %s", r.stderr)
	}
}

func TestConfigInitForASquad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "squadron.yaml")
	if r := run(t, "", "config", "init", "-path", path, "-teams", "tok"); r.code != 2 {
		t.Fatalf("clave inválida: code %d: %s", r.code, r.stderr)
	}
	if r := run(t, "", "config", "init", "-path", path, "-teams", "TOK, SHA"); r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "issue_keys: [TOK, SHA]") || !strings.Contains(string(data), "teams: [TOK, SHA]") {
		t.Fatalf("archivo:\n%s", data)
	}
	if r := run(t, "", "config", "validate", "-config", path); r.code != 0 {
		t.Fatalf("validate: %s", r.stderr)
	}
	// El archivo de un dev no enciende la revisión de PRs; el del tech lead sí.
	if strings.Contains(string(data), "\n  enabled: true") {
		t.Fatalf("el archivo de un dev enciende la revisión:\n%s", data)
	}
	lead := filepath.Join(t.TempDir(), "squadron.yaml")
	if r := run(t, "", "config", "init", "-path", lead, "-teams", "TOK", "-tech-lead"); r.code != 2 || !strings.Contains(r.stderr, "-orgs") {
		t.Fatalf("el tech lead sin organizaciones: code %d: %s", r.code, r.stderr)
	}
	if r := run(t, "", "config", "init", "-path", lead, "-teams", "TOK", "-tech-lead", "-orgs", "acme"); r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	data, err = os.ReadFile(lead)
	if err != nil || !strings.Contains(string(data), "\n  enabled: true") || !strings.Contains(string(data), "orgs: [acme]") {
		t.Fatalf("archivo del tech lead: %v\n%s", err, data)
	}
	if r := run(t, "", "config", "validate", "-config", lead); r.code != 0 {
		t.Fatalf("validate del tech lead: %s", r.stderr)
	}
}

// Si leer los registros de los agentes falla, el tope se compara con lo
// último guardado y la salida lo avisa: la squad no se traba.
func TestBudgetSurvivesUnreadableLogs(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "sq.db")
	locked := filepath.Join(os.Getenv("HOME"), ".claude", "projects", "bloqueado")
	if err := os.MkdirAll(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o700); os.RemoveAll(locked) })
	if r := run(t, "", "task", "add", "-db", db, "-kind", "issue", "-ref", "AI-5", "-title", "x"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	r := run(t, "", "delegate", "-role", "linear-ops", "-task", "1", "-catalog", "../models/testdata/capabilities.json",
		"-brief-dir", filepath.Join(dir, "briefs"), "-config", exampleConfig, "-db", db)
	// La carpeta ilegible se salta, las demás se leen y el aviso lo dice.
	if r.code != 0 || !strings.Contains(r.stdout, "no se pudieron leer") {
		t.Fatalf("code %d: %s %s", r.code, r.stdout, r.stderr)
	}
}

// Los agentes leen stdout: un fallo también sale ahí como JSON, y un error de
// uso no entierra el mensaje bajo la ayuda completa.
func TestFailuresAreJSONOnStdout(t *testing.T) {
	db := filepath.Join(t.TempDir(), "sq.db")
	r := run(t, "", "task", "show", "-db", db, "-id", "99")
	var out map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil || r.code != 1 || out["ok"] != false || out["error"] == "" {
		t.Fatalf("code %d, stdout %q (%v)", r.code, r.stdout, err)
	}
	r = run(t, "", "task", "add", "-db", db)
	out = nil
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil || r.code != 2 || out["usage"] != true {
		t.Fatalf("code %d, stdout %q (%v)", r.code, r.stdout, err)
	}
	if n := strings.Count(r.stderr, "\n"); n > 3 || !strings.Contains(r.stderr, "sq help task") {
		t.Fatalf("un error de uso debe ser corto y decir dónde está la ayuda (%d líneas): %s", n, r.stderr)
	}
}

// Un costo negativo o no numérico bajaría el gasto de la tarea.
func TestStepAddRejectsBadCosts(t *testing.T) {
	db := filepath.Join(t.TempDir(), "sq.db")
	if r := run(t, "", "task", "add", "-db", db, "-kind", "issue", "-ref", "AI-1", "-title", "t"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	for _, cost := range []string{"-5", "NaN", "Inf", "-Inf"} {
		r := run(t, "", "step", "add", "-db", db, "-task", "1", "-role", "implementer", "-provider", "codex", "-model", "m", "-status", "ok", "-cost", cost)
		if r.code != 2 {
			t.Errorf("-cost %s: code %d, want 2: %s", cost, r.code, r.stderr)
		}
	}
	if r := run(t, "", "step", "add", "-db", db, "-task", "1", "-role", "implementer", "-provider", "codex", "-model", "m", "-status", "ok", "-cost", "0.25"); r.code != 0 {
		t.Fatalf("un costo válido debe aceptarse: %s", r.stderr)
	}
}

// newCodeTask deja una tarea de tipo code con el entendimiento aprobado.
func newCodeTask(t *testing.T, db, typ string) {
	t.Helper()
	for _, args := range [][]string{
		{"task", "add", "-db", db, "-kind", "issue", "-ref", "AI-90", "-title", "x"},
		{"task", "move", "-db", db, "-id", "1", "-to", "analyzing"},
		{"task", "classify", "-db", db, "-config", exampleConfig, "-id", "1", "-type", typ, "-note", "prueba"},
	} {
		if r := run(t, "", args...); r.code != 0 {
			t.Fatalf("%v: %s", args, r.stderr)
		}
	}
	if r := run(t, "Entiendo que piden X.", "gate", "propose", "-db", db, "-task", "1", "-gate", "understanding"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	if r := run(t, "", "gate", "approve", "-db", db, "-task", "1", "-gate", "understanding", "-quote", "sí"); r.code != 0 {
		t.Fatal(r.stderr)
	}
}

// critic va solo a la familia que no escribió el plan, sin -avoid; y trabaja
// también en bugs.
func TestCriticAvoidsThePlanner(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "sq.db")
	newCodeTask(t, db, "bug")
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.AddDelegation(context.Background(), store.Delegation{TaskID: 1, Role: "planner", Provider: "codex", Family: "codex", Model: "gpt-6.2-sol"})
	st.Close()
	if err != nil {
		t.Fatal(err)
	}
	r := run(t, "", "delegate", "-role", "critic", "-task", "1", "-catalog", "../models/testdata/capabilities.json",
		"-brief-dir", filepath.Join(dir, "briefs"), "-config", exampleConfig, "-db", db)
	if r.code != 0 || !strings.Contains(r.stdout, `"providerInstanceId": "claudeAgent"`) {
		t.Fatalf("critic debía ir a claude sin -avoid: code %d: %s %s", r.code, r.stdout, r.stderr)
	}
	// task show deja ver a quién se le encargó qué, para retomar la tarea.
	show := run(t, "", "task", "show", "-db", db, "-config", exampleConfig, "-id", "1")
	var out struct {
		Delegations    []map[string]any
		WaitingOnHuman []any
		OverBudget     []any
	}
	if err := json.Unmarshal([]byte(show.stdout), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Delegations) != 2 || out.Delegations[1]["role"] != "critic" || out.WaitingOnHuman == nil || out.OverBudget == nil {
		t.Fatalf("task show = %s", show.stdout)
	}
}

// Un plan que usa un rol que el tipo de tarea no permite se rechaza al
// validarlo, no cuando sq delegate se niegue a mitad de camino.
func TestResultCheckValidatesPlanRolesForTheTask(t *testing.T) {
	db := filepath.Join(t.TempDir(), "sq.db")
	newCodeTask(t, db, "config")
	plan := "```json\n" + `{"status":"ok","summary":"plan","plan":{"size":"M","subtasks":[
		{"id":"a","role":"developer","title":"ajustar permisos"},
		{"id":"b","role":"browser-qa","title":"probar en el navegador","dependsOn":["a"]}]}}` + "\n```"
	r := run(t, plan, "result", "check", "-role", "planner", "-config", exampleConfig)
	if r.code != 0 {
		t.Fatalf("sin -task el plan es válido: %s %s", r.stdout, r.stderr)
	}
	r = run(t, plan, "result", "check", "-role", "planner", "-config", exampleConfig, "-db", db, "-task", "1")
	if r.code != 1 || !strings.Contains(r.stdout, "browser-qa") || !strings.Contains(r.stdout, `tipo \"config\"`) {
		t.Fatalf("code %d: %s", r.code, r.stdout)
	}
}

// Un approve con un hallazgo importante se contradice: lo importante se
// corrige antes del merge.
func TestApproveCannotCarryMajorFindings(t *testing.T) {
	answer := "```json\n" + `{"status":"ok","summary":"bien","verdict":"approve","findings":[{"severity":"major","message":"falta validar"}]}` + "\n```"
	r := run(t, answer, "result", "check", "-role", "reviewer", "-config", exampleConfig)
	if r.code != 1 || !strings.Contains(r.stdout, "major") {
		t.Fatalf("code %d: %s", r.code, r.stdout)
	}
	ok := strings.Replace(answer, "major", "minor", 1)
	if r := run(t, ok, "result", "check", "-role", "reviewer", "-config", exampleConfig); r.code != 0 {
		t.Fatalf("un approve con sugerencias menores es válido: %s", r.stdout)
	}
}

// sq config show da a las skills los valores vigentes, sin secretos.
func TestConfigShow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "squadron.yaml")
	body := "version: 1\nreview:\n  tech_lead: ana-lead\n  issue_keys: [TOK]\n  bot_token_env: SQ_BOT\npolicy:\n  max_changed_lines: 600\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SQ_BOT", "valor-que-no-debe-salir")
	r := run(t, "", "config", "show", "-config", path)
	var out struct {
		Review struct {
			Enabled        bool
			TechLead       string
			IssueKeys      []string
			Orgs           []string
			ServiceAccount bool
		}
		Policy struct{ MaxChangedLines int }
	}
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil || r.code != 0 {
		t.Fatalf("code %d: %v: %s", r.code, err, r.stdout)
	}
	if out.Review.Enabled || out.Review.TechLead != "ana-lead" || len(out.Review.IssueKeys) != 1 || out.Review.Orgs == nil ||
		!out.Review.ServiceAccount || out.Policy.MaxChangedLines != 600 {
		t.Fatalf("config show = %s", r.stdout)
	}
	if strings.Contains(r.stdout, "valor-que-no-debe-salir") || strings.Contains(r.stdout, "SQ_BOT") {
		t.Fatalf("config show no debe mostrar la cuenta de servicio: %s", r.stdout)
	}
}

// Cada comando tiene su ayuda: sus opciones, no la ayuda general entera.
func TestHelpPerCommand(t *testing.T) {
	for _, args := range [][]string{{"pr", "merge", "-h"}, {"help", "pr", "merge"}} {
		r := run(t, "", args...)
		if r.code != 0 || !strings.Contains(r.stdout, "-dry-run") || !strings.Contains(r.stdout, "sq pr merge") || strings.Contains(r.stdout, "sq task add") {
			t.Fatalf("%v: code %d: %s", args, r.code, r.stdout)
		}
	}
	for _, args := range [][]string{{"help", "task"}, {"task", "-h"}, {"task"}} {
		r := run(t, "", args...)
		if r.code != 0 || !strings.Contains(r.stdout, "sq task classify") || strings.Contains(r.stdout, "sq pr sync") {
			t.Fatalf("%v: code %d: %s", args, r.code, r.stdout)
		}
	}
	if r := run(t, "", "help"); r.code != 0 || !strings.Contains(r.stdout, "sq pr sync") || !strings.Contains(r.stdout, "sq task add") {
		t.Fatalf("la ayuda general debe listar todo: %s", r.stdout)
	}
	if r := run(t, "", "help", "nada"); r.code != 2 || !strings.Contains(r.stderr, "sq help") {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	// Todos los comandos de la ayuda general responden a -h con sus opciones.
	for line := range strings.SplitSeq(helpText, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "sq" || !strings.HasPrefix(line, "  sq ") {
			continue
		}
		cmd := []string{f[1]}
		switch f[1] {
		case "version":
			continue
		case "doctor", "update", "trust", "delegate", "backup", "clean", "start", "progress", "brief": // comandos de una sola palabra
		default:
			cmd = append(cmd, strings.Split(f[2], "|")[0])
		}
		if r := run(t, "", append(cmd, "-h")...); r.code != 0 || !strings.Contains(r.stdout, "Opciones:") {
			t.Errorf("sq %s -h: code %d: %s%s", strings.Join(cmd, " "), r.code, r.stdout, r.stderr)
		}
	}
}

// Las plantillas viajan en el binario: quien no clonó el repo las saca de ahí.
func TestTemplatesExport(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "plantillas")
	r := run(t, "", "templates", "export", "-dir", dir)
	if r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	for _, f := range []string{"github/pull_request_template.md", "github/workflows/pr-first-pass.yml", "t3/sq-barrido"} {
		info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f)))
		if err != nil {
			t.Fatalf("falta %s: %v", f, err)
		}
		if f == "t3/sq-barrido" && info.Mode().Perm()&0o100 == 0 {
			t.Fatalf("el script del barrido debe quedar ejecutable: %v", info.Mode())
		}
	}
}

// El tope de gasto cuenta también el hilo que orquesta la tarea, no solo los
// agentes delegados; una marca de otra base no se le cobra a nadie.
func TestBudgetCountsTheLeadThread(t *testing.T) {
	dir := t.TempDir()
	db, briefs := filepath.Join(dir, "sq.db"), filepath.Join(dir, "briefs")
	cfg := filepath.Join(dir, "squadron.yaml")
	if err := os.WriteFile(cfg, []byte("version: 1\npolicy:\n  task_budget_tokens: 1000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sq := func(args ...string) cmdResult {
		t.Helper()
		return run(t, "", append(args, "-config", cfg, "-db", db)...)
	}
	r := run(t, "", "task", "add", "-db", db, "-kind", "issue", "-ref", "AI-900", "-title", "Spike")
	var added struct{ Task struct{ Thread string } }
	if err := json.Unmarshal([]byte(r.stdout), &added); err != nil || !strings.HasPrefix(added.Task.Thread, "sq-task:AI-900@") {
		t.Fatalf("task add debe imprimir la marca del hilo: %v: %s", err, r.stdout)
	}
	if r := sq("task", "classify", "-id", "1", "-type", "report", "-note", "spike"); r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	triage := []string{"delegate", "-role", "linear-ops", "-task", "1", "-catalog", "../models/testdata/capabilities.json", "-brief-dir", briefs}
	if r := sq(triage...); r.code != 0 || !strings.Contains(r.stdout, added.Task.Thread) {
		t.Fatalf("delegate debe pasar e imprimir la marca: code %d: %s %s", r.code, r.stdout, r.stderr)
	}

	logs := filepath.Join(os.Getenv("HOME"), ".claude", "projects", "hilo-lead")
	t.Cleanup(func() { os.RemoveAll(logs) })
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	thread := func(name, mark string) {
		t.Helper()
		log := `{"type":"user","timestamp":"2026-12-04T03:00:00.000Z","message":{"role":"user","content":"trabaja AI-900 con la squad"}}` + "\n" +
			`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"Bash","input":{"command":"sq delegate -role linear-ops -task 1 -catalog c.json"}}]}}` + "\n" +
			`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","content":"{\"thread\": \"` + mark + `\"}"}]}}` + "\n" +
			`{"type":"assistant","timestamp":"2026-12-04T03:01:00.000Z","message":{"id":"msg_lead","model":"claude-opus-5-5","usage":{"input_tokens":900,"cache_read_input_tokens":50000,"output_tokens":300}}}` + "\n"
		if err := os.WriteFile(filepath.Join(logs, name), []byte(log), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// La marca de otra base (misma referencia, otro instante) no cuenta.
	thread("ajeno.jsonl", "sq-task:AI-900@1000000000000")
	if r := sq(triage...); r.code != 0 {
		t.Fatalf("un hilo de otra base no gasta el presupuesto de esta tarea: %s", r.stderr)
	}
	thread("lead.jsonl", added.Task.Thread)
	r = sq(triage...)
	if r.code == 0 || !strings.Contains(r.stderr, "1200 tokens (tope 1000)") {
		t.Fatalf("el hilo del tech lead debía agotar el tope; code %d: %s", r.code, r.stderr)
	}
	if r := sq("usage", "report", "-ref", "AI-900"); !strings.Contains(r.stdout, `"role": "tech-lead"`) {
		t.Fatalf("el informe debe mostrar el consumo del tech lead: %s", r.stdout)
	}
}
