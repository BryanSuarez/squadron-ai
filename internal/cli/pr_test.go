package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeGH simula a gh con un PR que el autor puede ir cambiando.
type fakeGH struct {
	state, sha, checks string
	queue              bool // la merge queue deja el PR abierto tras gh pr merge
	calls              []string
	envs               [][]string // entorno de cada llamada, en el mismo orden que calls
	posted             []string   // cuerpo JSON de cada revisión publicada
	approvals          []string
	mergeErr           error  // gh pr merge falla con este error
	down               bool   // no se puede leer ningún PR
	files              string // lista de archivos del PR; vacía = dos archivos chicos
	additions, changed int    // tamaño del PR; cero = 90 líneas en 2 archivos
	postErr            error  // publicar una revisión (no la aprobación) falla con este error
	reviews            string // revisiones ya publicadas en el PR, una por línea (JSON)
}

func newFakeGH() *fakeGH {
	return &fakeGH{state: "OPEN", sha: "sha1", checks: `{"name":"test","status":"COMPLETED","conclusion":"SUCCESS"}`}
}

func (f *fakeGH) run(_ context.Context, stdin []byte, env []string, args ...string) ([]byte, error) {
	joined := strings.Join(args, " ")
	f.calls = append(f.calls, joined)
	f.envs = append(f.envs, env)
	switch {
	case f.down && strings.HasPrefix(joined, "pr view"):
		return nil, errors.New("gh pr view: error connecting to api.github.com")
	case strings.HasPrefix(joined, "search prs"):
		return []byte(`[{"number":42,"title":"feat(hunting): ranking (AI-640)","repository":{"nameWithOwner":"acme/app"}}]`), nil
	case strings.HasPrefix(joined, "pr view 42"):
		return []byte(fmt.Sprintf(`{"number":42,"title":"feat(hunting): ranking (AI-640)","url":"https://github.com/acme/app/pull/42",
			"author":{"login":"dev1"},"body":"","state":%q,"isDraft":false,"headRefName":"feature/ai-640","headRefOid":%q,
			"baseRefName":"main","additions":%d,"deletions":10,"changedFiles":%d,"mergeable":"MERGEABLE",
			"mergedBy":null,"createdAt":"2026-12-01T10:00:00Z","updatedAt":"2026-12-02T10:00:00Z",
			"statusCheckRollup":[%s]}`, f.state, f.sha, max(f.additions, 90), max(f.changed, 2), f.checks)), nil
	case strings.HasPrefix(joined, "api --paginate") && strings.Contains(joined, "/reviews"):
		return []byte(f.reviews), nil
	case strings.HasPrefix(joined, "api --paginate") && f.files != "":
		return []byte(f.files), nil
	case strings.HasPrefix(joined, "api --paginate"):
		return []byte("f\tsrc/ranking.ts\nf\tsrc/ranking.test.ts\n"), nil
	case strings.HasPrefix(joined, "api --method POST"):
		if strings.Contains(string(stdin), `"event":"APPROVE"`) {
			f.approvals = append(f.approvals, string(stdin))
		} else {
			if f.postErr != nil {
				return nil, f.postErr
			}
			f.posted = append(f.posted, string(stdin))
		}
		return []byte(`{}`), nil
	case strings.HasPrefix(joined, "pr merge") && f.mergeErr != nil:
		return nil, f.mergeErr
	case strings.HasPrefix(joined, "pr merge") && !f.queue:
		f.state = "MERGED"
	}
	return []byte(""), nil
}

func (f *fakeGH) called(prefix string) bool {
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

type prEnv struct {
	t   *testing.T
	gh  *fakeGH
	db  string
	cfg string // vacío = la del tech lead: el ejemplo con la revisión encendida
}

// techLeadConfig escribe el squadron.yaml de un tech lead: solo enciende la
// revisión de PRs sobre los valores por defecto.
func techLeadConfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "squadron.yaml")
	if err := os.WriteFile(path, []byte("version: 1\nreview:\n  enabled: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (e prEnv) sq(stdin string, args ...string) cmdResult {
	e.t.Helper()
	var out, errOut bytes.Buffer
	cfg := e.cfg
	if cfg == "" {
		cfg = techLeadConfig(e.t)
	}
	args = append(args, "-config", cfg, "-db", e.db)
	code := runWith(context.Background(), args, strings.NewReader(stdin), &out, &errOut, e.gh.run)
	return cmdResult{code, out.String(), errOut.String()}
}

// ok corre sq, exige código 0 y decodifica la salida.
func (e prEnv) ok(stdin string, args ...string) map[string]any {
	e.t.Helper()
	r := e.sq(stdin, args...)
	if r.code != 0 {
		e.t.Fatalf("%v: code %d\nstdout: %s\nstderr: %s", args, r.code, r.stdout, r.stderr)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil {
		e.t.Fatalf("%v: %v\n%s", args, err, r.stdout)
	}
	return out
}

func (e prEnv) next() string {
	e.t.Helper()
	q := e.ok("", "pr", "sync")["queue"].([]any)
	if len(q) != 1 {
		e.t.Fatalf("queue = %v", q)
	}
	return q[0].(map[string]any)["next"].(string)
}

const catalog = "../models/testdata/capabilities.json"

// delegate pide un encargo de revisión y devuelve su id y proveedor.
func (e prEnv) delegate(avoid string) (int, string) {
	e.t.Helper()
	args := []string{"delegate", "-role", "team-pr-reviewer", "-task", "1", "-catalog", catalog, "-brief-dir", filepath.Join(filepath.Dir(e.db), "briefs")}
	if avoid != "" {
		args = append(args, "-avoid", avoid)
	}
	out := e.ok("", args...)
	asg, ok := out["assignment"].(map[string]any)
	if !ok {
		e.t.Fatalf("delegate sin encargo: %v", out)
	}
	return int(asg["id"].(float64)), asg["provider"].(string)
}

// review delega a los dos proveedores y registra sus veredictos.
func (e prEnv) review(first, second string) {
	e.t.Helper()
	a1, p1 := e.delegate("")
	a2, _ := e.delegate(p1)
	e.ok(first, "pr", "verdict", "-assignment", fmt.Sprint(a1))
	e.ok(second, "pr", "verdict", "-assignment", fmt.Sprint(a2))
}

// Con el hub y la cuenta personal habilitados, el segundo revisor no puede
// ser el mismo proveedor desde la otra cuenta: la revisión cruzada compara
// familias, no instancias.
func TestPRReviewCrossesFamiliesNotInstances(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.ok("", "pr", "sync")
	briefs := filepath.Join(t.TempDir(), "briefs")
	hub := "../models/testdata/capabilities_hub.json"
	delegate := func(avoid ...string) (map[string]any, map[string]any) {
		t.Helper()
		args := append([]string{"delegate", "-role", "team-pr-reviewer", "-task", "1", "-catalog", hub, "-brief-dir", briefs}, avoid...)
		out := e.ok("", args...)
		return out, out["assignment"].(map[string]any)
	}

	// prefer_providers pone el hub primero.
	out1, a1 := delegate()
	if a1["provider"] != "codexHub" || a1["family"] != "codex" || out1["family"] != "codex" {
		t.Fatalf("primer revisor = %v (familia %v)", a1, out1["family"])
	}
	// Sin -avoid, el segundo revisor sale solo de la otra familia: la del
	// primero tiene un encargo pendiente sobre este commit.
	out2, a2 := delegate()
	if a2["provider"] != "claudeHub" || a2["family"] != "claudeAgent" || fmt.Sprint(out2["avoided"]) != "[codex]" {
		t.Fatalf("segundo revisor = %v (evitó %v)", a2, out2["avoided"])
	}
	// Un -avoid explícito manda, y evitar codexHub evita también la cuenta
	// personal de Codex.
	if _, a3 := delegate("-avoid", "codexHub"); a3["provider"] != "claudeHub" {
		t.Fatalf("con -avoid codexHub = %v", a3)
	}

	e.ok(reviewerSays("approve", ""), "pr", "verdict", "-assignment", fmt.Sprint(a1["id"]))
	v := e.ok(reviewerSays("approve", ""), "pr", "verdict", "-assignment", fmt.Sprint(a2["id"]))
	if d := v["round"].(map[string]any)["decision"]; d != "approve" {
		t.Fatalf("decision = %v, want approve", d)
	}
}

func reviewerSays(verdict string, findings string) string {
	return fmt.Sprintf("Revisé el diff.\n\n```json\n{\"status\":\"ok\",\"summary\":\"%s\",\"verdict\":%q,\"findings\":[%s]}\n```\n",
		verdict, verdict, findings)
}

func TestPRReviewEndToEnd(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}

	// 1. El PR entra a la cola, enlazado a su tarea de Linear.
	sync := e.ok("", "pr", "sync")
	item := sync["queue"].([]any)[0].(map[string]any)
	if item["linkedIssue"] != "AI-640" || item["next"] != "review" || sync["mode"] != "calibration" {
		t.Fatalf("sync = %v", sync)
	}

	// 2. Revisión cruzada: con un solo proveedor no alcanza, y el proveedor
	// sale del encargo que creó sq, no de quien registra el veredicto.
	blocker := `{"severity":"blocker","file":"src/ranking.ts","line":12,"message":"Divide por cero si no hay candidatos."}`
	a1, p1 := e.delegate("")
	a2, p2 := e.delegate(p1)
	if p1 == p2 {
		t.Fatalf("los dos encargos cayeron en %s", p1)
	}
	v := e.ok(reviewerSays("request_changes", blocker), "pr", "verdict", "-assignment", fmt.Sprint(a1))
	if v["assessment"].(map[string]any)["next"] != "review" {
		t.Fatalf("con un revisor: %v", v["assessment"])
	}
	// Un encargo aporta un solo veredicto.
	if r := e.sq(reviewerSays("approve", ""), "pr", "verdict", "-assignment", fmt.Sprint(a1)); r.code == 0 {
		t.Fatal("el mismo encargo no puede votar dos veces")
	}
	e.ok(reviewerSays("request_changes", ""), "pr", "verdict", "-assignment", fmt.Sprint(a2))
	if n := e.next(); n != "post" {
		t.Fatalf("next = %s, want post", n)
	}

	// 3. Modo calibración: nada sale a GitHub sin que el humano apruebe el texto.
	post := e.ok("", "pr", "post", "-task", "1")
	if post["posted"] != false || post["needs"] != "publish" || e.gh.called("api --method POST") {
		t.Fatalf("post sin aprobar = %v", post)
	}
	draft, err := os.ReadFile(post["draftPath"].(string))
	if err != nil || !strings.Contains(string(draft), "Divide por cero") {
		t.Fatalf("borrador: %v\n%s", err, draft)
	}
	e.ok("", "gate", "approve", "-task", "1", "-gate", "publish", "-quote", "sí, publícalo",
		"-proposal", fmt.Sprint(post["proposalId"]))
	post = e.ok("", "pr", "post", "-task", "1")
	if post["posted"] != true || post["inlineComments"] != float64(0) {
		t.Fatalf("post = %v", post)
	}
	// Se publica exactamente el texto que aprobó el humano, nada más.
	var sent struct {
		Body     string `json:"body"`
		Event    string `json:"event"`
		CommitID string `json:"commit_id"`
		Comments []any  `json:"comments"`
	}
	if err := json.Unmarshal([]byte(e.gh.posted[0]), &sent); err != nil {
		t.Fatal(err)
	}
	if sent.Body != string(draft) || sent.Event != "REQUEST_CHANGES" || sent.CommitID != "sha1" || len(sent.Comments) != 0 {
		t.Fatalf("revisión publicada: %+v", sent)
	}
	// La misma ronda no se publica dos veces y ahora le toca al autor.
	if r := e.sq("", "pr", "post", "-task", "1"); r.code == 0 || !strings.Contains(r.stderr, "ya se publicó una revisión sobre el commit sha1") {
		t.Fatalf("doble publicación: %d %s", r.code, r.stderr)
	}
	if n := e.next(); n != "wait_author" {
		t.Fatalf("next = %s, want wait_author", n)
	}

	// 4. El autor corrige: commit nuevo, ronda 2.
	e.gh.sha = "sha2"
	if n := e.next(); n != "review" {
		t.Fatalf("next = %s, want review", n)
	}
	e.review(reviewerSays("approve", ""),
		reviewerSays("approve", `{"severity":"nit","file":"src/ranking.ts","line":3,"message":"Nombre poco claro."}`))
	// Autonomía 0 en el ejemplo: el merge lo decide el humano.
	if n := e.next(); n != "ask_human" {
		t.Fatalf("next = %s, want ask_human", n)
	}

	// 5. Si los checks se ponen en rojo, ni el humano puede mergear.
	e.gh.checks = `{"name":"test","status":"COMPLETED","conclusion":"FAILURE"}`
	if r := e.sq("", "pr", "merge", "-task", "1"); r.code != 1 || !strings.Contains(r.stdout, "checks en rojo") {
		t.Fatalf("merge con checks en rojo: %d %s", r.code, r.stdout)
	}
	e.gh.checks = `{"name":"test","status":"COMPLETED","conclusion":"SUCCESS"}`

	// 6. Compuerta merge: sq propone, el humano aprueba, sq mergea.
	merge := e.ok("", "pr", "merge", "-task", "1")
	if merge["merged"] != false || merge["needs"] != "merge" || e.gh.called("pr merge") {
		t.Fatalf("merge sin aprobar = %v", merge)
	}
	if !strings.Contains(merge["proposal"].(string), "AI-640") {
		t.Fatalf("briefing sin la tarea: %s", merge["proposal"])
	}
	e.ok("", "gate", "approve", "-task", "1", "-gate", "merge", "-quote", "dale, mergea", "-proposal", fmt.Sprint(merge["proposalId"]))
	merge = e.ok("", "pr", "merge", "-task", "1")
	if merge["merged"] != true || merge["approvedByHuman"] != true {
		t.Fatalf("merge = %v", merge)
	}
	if len(e.gh.approvals) != 1 || !strings.Contains(e.gh.approvals[0], `"commit_id":"sha2"`) ||
		!e.gh.called("pr merge 42 -R acme/app --squash --match-head-commit sha2") {
		t.Fatalf("approvals = %v\ncalls = %v", e.gh.approvals, e.gh.calls)
	}
	show := e.ok("", "task", "show", "-id", "1")
	if show["task"].(map[string]any)["state"] != "done" {
		t.Fatalf("task = %v", show["task"])
	}

	// 7. Métricas.
	m := e.ok("", "pr", "metrics")
	if m["merged"] != float64(1) || m["mergedWithoutHuman"] != float64(0) || m["changesRequested"] != float64(1) || m["avgRounds"] != float64(2) {
		t.Fatalf("metrics = %v", m)
	}
}

func TestPRMergeRefusesUnreviewedCommits(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.ok("", "pr", "sync")
	e.review(reviewerSays("approve", ""), reviewerSays("approve", ""))
	e.ok("", "pr", "merge", "-task", "1") // propone la compuerta
	e.ok("", "gate", "approve", "-task", "1", "-gate", "merge", "-quote", "sí")

	// El autor empuja algo después de la aprobación: esa aprobación no vale
	// para el commit nuevo.
	e.gh.sha = "sha-sorpresa"
	r := e.sq("", "pr", "merge", "-task", "1")
	if r.code != 1 || !strings.Contains(r.stdout, "falta la revisión cruzada del commit sha-sor") || e.gh.called("pr merge") {
		t.Fatalf("code %d: %s", r.code, r.stdout)
	}
}

func TestPRSyncClosesMergedPRs(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.ok("", "pr", "sync")
	e.gh.state = "MERGED"
	out := e.ok("", "pr", "sync")
	if closed := out["closed"].([]any); len(closed) != 1 {
		t.Fatalf("closed = %v", out)
	}
	if q := out["queue"].([]any); len(q) != 0 {
		t.Fatalf("queue = %v", q)
	}
	// Ya no se vuelve a consultar: la tarea quedó cerrada.
	if show := e.ok("", "task", "show", "-id", "1"); show["task"].(map[string]any)["state"] != "closed" {
		t.Fatalf("task = %v", show["task"])
	}
}

func TestPRVerdictRejectsInvalidReviews(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.ok("", "pr", "sync")
	// Aprobar con un bloqueante no cumple el contrato.
	bad := reviewerSays("approve", `{"severity":"blocker","message":"rompe el login"}`)
	a, _ := e.delegate("")
	if r := e.sq(bad, "pr", "verdict", "-assignment", fmt.Sprint(a)); r.code != 1 || !strings.Contains(r.stdout, `"valid": false`) {
		t.Fatalf("code %d: %s", r.code, r.stdout)
	}
	// Un revisor bloqueado no cuenta como veredicto.
	blocked := "```json\n{\"status\":\"blocked\",\"summary\":\"no pude correr las pruebas\",\"risks\":[\"falta .env\"]}\n```"
	if r := e.sq(blocked, "pr", "verdict", "-assignment", fmt.Sprint(a)); r.code != 1 || !strings.Contains(r.stdout, `"recorded": false`) {
		t.Fatalf("code %d: %s", r.code, r.stdout)
	}
	if n := e.next(); n != "review" {
		t.Fatalf("next = %s", n)
	}
}

func TestPRCommentNeedsTheHumanEvenInPublishMode(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.ok("", "pr", "sync")
	msg := "Este PR mezcla dos features; ¿lo puedes dividir en dos PRs?"
	out := e.ok(msg, "pr", "post", "-task", "1", "-message", "-")
	if out["needs"] != "publish" || !strings.Contains(out["proposal"].(string), msg) {
		t.Fatalf("out = %v", out)
	}
	e.ok("", "gate", "approve", "-task", "1", "-gate", "publish", "-quote", "sí, pídele que lo divida")
	if out := e.ok(msg, "pr", "post", "-task", "1", "-message", "-"); out["posted"] != true {
		t.Fatalf("out = %v", out)
	}
	if !strings.Contains(e.gh.posted[0], `"event":"COMMENT"`) {
		t.Fatalf("posted = %s", e.gh.posted[0])
	}
	if n := e.next(); n != "wait_author" {
		t.Fatalf("next = %s", n)
	}
}

func TestPRVerdictRejectsLateResults(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.ok("", "pr", "sync")
	a, _ := e.delegate("")
	// Mientras el revisor trabaja sobre sha1, el autor empuja sha2.
	e.gh.sha = "sha2"
	e.ok("", "pr", "sync")
	r := e.sq(reviewerSays("approve", ""), "pr", "verdict", "-assignment", fmt.Sprint(a))
	if r.code == 0 || !strings.Contains(r.stderr, "revisó el commit sha1 y el PR va en sha2") {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
}

func TestPRPostRefusesRedChecks(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.ok("", "pr", "sync")
	e.review(reviewerSays("request_changes", ""), reviewerSays("request_changes", ""))
	e.gh.checks = `{"name":"test","status":"COMPLETED","conclusion":"FAILURE"}`
	if r := e.sq("", "pr", "post", "-task", "1"); r.code != 1 || !strings.Contains(r.stdout, "checks en rojo") || len(e.gh.posted) != 0 {
		t.Fatalf("code %d: %s", r.code, r.stdout)
	}
}

func TestPRMergeApprovalIsForTheBriefingTheHumanSaw(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.ok("", "pr", "sync")
	e.review(reviewerSays("approve", ""), reviewerSays("approve", ""))
	first := e.ok("", "pr", "merge", "-task", "1")
	// El autor empuja, se revisa de nuevo y se propone otro briefing…
	e.gh.sha = "sha2"
	e.ok("", "pr", "sync")
	e.review(reviewerSays("approve", ""), reviewerSays("approve", ""))
	e.ok("", "pr", "merge", "-task", "1")
	// …el «sí» que el humano dio al primero no sirve para el segundo.
	r := e.sq("", "gate", "approve", "-task", "1", "-gate", "merge", "-quote", "sí", "-proposal", fmt.Sprint(first["proposalId"]))
	if r.code == 0 || !strings.Contains(r.stderr, "propuesta cambió") || e.gh.called("pr merge") {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
}

func TestPRMergeQueueIsNotADoneMerge(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.gh.queue = true
	e.ok("", "pr", "sync")
	e.review(reviewerSays("approve", ""), reviewerSays("approve", ""))
	m := e.ok("", "pr", "merge", "-task", "1")
	e.ok("", "gate", "approve", "-task", "1", "-gate", "merge", "-quote", "sí", "-proposal", fmt.Sprint(m["proposalId"]))
	if m := e.ok("", "pr", "merge", "-task", "1"); m["merged"] != false || m["queued"] != true {
		t.Fatalf("merge = %v", m)
	}
	// Cuando GitHub confirma, el sync lo reconoce como merge de la squad.
	e.gh.state = "MERGED"
	out := e.ok("", "pr", "sync")
	if closed := out["closed"].([]any); len(closed) != 1 || !strings.Contains(fmt.Sprint(closed[0]), "mergeado por la squad") {
		t.Fatalf("sync = %v", out)
	}
	if show := e.ok("", "task", "show", "-id", "1"); show["task"].(map[string]any)["state"] != "done" {
		t.Fatalf("task = %v", show["task"])
	}
	if m := e.ok("", "pr", "metrics"); m["merged"] != float64(1) {
		t.Fatalf("metrics = %v", m)
	}
}

func TestPRSyncReopensClosedPRs(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.ok("", "pr", "sync")
	e.gh.state = "CLOSED"
	e.ok("", "pr", "sync")
	e.gh.state = "OPEN"
	if n := e.next(); n != "review" {
		t.Fatalf("next = %s", n)
	}
}

// Con autonomía 2, sq mergea solo con una cuenta de servicio. Con la cuenta
// del humano pide su autorización: la aprobación saldría a su nombre.
func TestPRMergeNeverApprovesAsTheHumanAlone(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "squadron.yaml")
	autonomous := `version: 1
task_types:
  review:
    description: Revisar el PR de un colaborador del equipo.
    roles: [team-pr-reviewer, reviewer, security, mentor]
    autonomy: 2
review:
  enabled: true
  mode: publish
  bot_token_env: SQ_TEST_BOT_TOKEN
`
	if err := os.WriteFile(cfg, []byte(autonomous), 0o600); err != nil {
		t.Fatal(err)
	}
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(dir, "sq.db"), cfg: cfg}
	e.ok("", "pr", "sync")
	e.review(reviewerSays("approve", ""), reviewerSays("approve", ""))

	t.Setenv("SQ_TEST_BOT_TOKEN", "")
	// -dry-run cuenta qué haría sin proponer nada.
	dry := e.ok("", "pr", "merge", "-task", "1", "-dry-run")
	if dry["needs"] != "merge" || dry["proposalId"] != nil {
		t.Fatalf("dry-run = %v", dry)
	}
	if st := e.ok("", "gate", "status", "-task", "1"); len(st["status"].(map[string]any)) != 0 {
		t.Fatalf("el dry-run no propone compuertas: %v", st)
	}
	merge := e.ok("", "pr", "merge", "-task", "1")
	if merge["needs"] != "merge" || !strings.Contains(fmt.Sprint(merge["why"]), "saldría a tu nombre") || e.gh.called("pr merge") {
		t.Fatalf("sin bot = %v", merge)
	}

	t.Setenv("SQ_TEST_BOT_TOKEN", "token-de-prueba")
	merge = e.ok("", "pr", "merge", "-task", "1")
	if merge["merged"] != true || merge["approvedByHuman"] != false || merge["identity"] != "bot" {
		t.Fatalf("con bot = %v", merge)
	}
	// Lo que dice identity es lo que pasó en GitHub: la aprobación y el merge
	// salieron con el token de la cuenta de servicio, no con la del humano.
	wrote := 0
	for i, call := range e.gh.calls {
		if !strings.HasPrefix(call, "api --method POST") && !strings.HasPrefix(call, "pr merge") {
			continue
		}
		wrote++
		if !slices.Contains(e.gh.envs[i], "GH_TOKEN=token-de-prueba") {
			t.Fatalf("%q salió con la cuenta del humano (env %v)", call, e.gh.envs[i])
		}
	}
	if wrote != 2 || len(e.gh.approvals) != 1 {
		t.Fatalf("se esperaban una aprobación y un merge: %d escrituras, %d aprobaciones", wrote, len(e.gh.approvals))
	}
}

// Un revisor que nunca dio veredicto no traba la ronda: si con su encargo
// pendiente no queda otra familia, sq lo ignora y lo dice.
func TestPRStalePendingAssignmentDoesNotBlock(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.ok("", "pr", "sync")
	briefs := filepath.Join(t.TempDir(), "briefs")
	hub := "../models/testdata/capabilities_hub.json"
	delegate := func() map[string]any {
		t.Helper()
		return e.ok("", "delegate", "-role", "team-pr-reviewer", "-task", "1", "-catalog", hub, "-brief-dir", briefs)
	}
	delegate() // codexHub: queda bloqueado y nunca responde
	second := delegate()["assignment"].(map[string]any)
	e.ok(reviewerSays("approve", ""), "pr", "verdict", "-assignment", fmt.Sprint(second["id"]))

	third := delegate()
	if third["family"] != "codex" || third["note"] == nil {
		t.Fatalf("tercer revisor = %v", third)
	}
}

// La revisión la detona solo el tech lead. En la instalación de un dev (los
// valores por defecto) ningún comando que revisa hace nada: no consulta
// GitHub, no crea la base y dice a quién pedirle la revisión.
func TestPRReviewOnlyRunsForTheTechLead(t *testing.T) {
	dir := t.TempDir()
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(dir, "sq.db"), cfg: exampleConfig}
	for _, args := range [][]string{
		{"pr", "sync"},
		{"pr", "show", "-task", "1"},
		{"pr", "verdict", "-assignment", "1"},
		{"pr", "post", "-task", "1"},
		{"pr", "merge", "-task", "1"},
	} {
		r := e.sq("", args...)
		if r.code != 1 || !strings.Contains(r.stderr, "apagada") || !strings.Contains(r.stderr, "tech lead") {
			t.Fatalf("sq %v: code %d: %s", args, r.code, r.stderr)
		}
	}
	if len(e.gh.calls) != 0 {
		t.Fatalf("consultó GitHub con la revisión apagada: %v", e.gh.calls)
	}
	if _, err := os.Stat(e.db); !os.IsNotExist(err) {
		t.Fatalf("creó la base con la revisión apagada: %v", err)
	}

	// El tech lead la enciende en su squadron.yaml y la cola aparece.
	e.cfg = techLeadConfig(t)
	if out := e.ok("", "pr", "sync"); len(out["queue"].([]any)) != 1 {
		t.Fatalf("cola del tech lead: %v", out)
	}
}

// La squad solo lee los PRs de las organizaciones o repos del tech lead: uno
// de fuera no entra a la cola ni se consulta en GitHub, aunque pida revisión.
func TestPRSyncStaysInScope(t *testing.T) {
	dir := t.TempDir()
	write := func(review string) string {
		path := filepath.Join(t.TempDir(), "squadron.yaml")
		if err := os.WriteFile(path, []byte("version: 1\nreview:\n  enabled: true\n"+review), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(dir, "sq.db"), cfg: write("  orgs: [otra-org]\n")}
	out := e.ok("", "pr", "sync")
	if len(out["queue"].([]any)) != 0 || fmt.Sprint(out["outOfScope"]) != "[acme/app#42]" || out["warning"] != nil {
		t.Fatalf("fuera de alcance = %v", out)
	}
	if e.gh.called("pr view") {
		t.Fatalf("leyó un PR fuera de alcance: %v", e.gh.calls)
	}
	if tasks := e.ok("", "pr", "metrics"); tasks["prs"] != float64(0) {
		t.Fatalf("creó una tarea para un PR fuera de alcance: %v", tasks)
	}

	for _, scope := range []string{"  orgs: [ACME]\n", "  repos: [acme/app]\n"} {
		e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db"), cfg: write(scope)}
		if out := e.ok("", "pr", "sync"); len(out["queue"].([]any)) != 1 || len(out["outOfScope"].([]any)) != 0 {
			t.Fatalf("%s: %v", scope, out)
		}
	}

	// Sin límite funciona como antes, pero lo avisa en cada sync.
	e = prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	if out := e.ok("", "pr", "sync"); len(out["queue"].([]any)) != 1 || !strings.Contains(fmt.Sprint(out["warning"]), "review.orgs") {
		t.Fatalf("sin límite = %v", out)
	}
}

// La sesión muere después de delegar a los dos revisores y ninguno responde:
// la corrida siguiente puede delegar de nuevo, y sq dice que ignoró los
// encargos colgados.
func TestPRTwoPendingAssignmentsDoNotBlock(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.ok("", "pr", "sync")
	briefs := filepath.Join(t.TempDir(), "briefs")
	delegate := func() map[string]any {
		t.Helper()
		return e.ok("", "delegate", "-role", "team-pr-reviewer", "-task", "1", "-catalog", "../models/testdata/capabilities_hub.json", "-brief-dir", briefs)
	}
	first, second := delegate(), delegate()
	if first["family"] == second["family"] {
		t.Fatalf("los dos primeros encargos deben ir a familias distintas: %v y %v", first["family"], second["family"])
	}
	third := delegate()
	if third["assignment"] == nil || third["note"] == nil {
		t.Fatalf("con dos encargos colgados debía delegar de nuevo y avisarlo: %v", third)
	}
}

// sq delegate lee el PR de GitHub antes de fijar el commit: no encarga la
// revisión de un commit que el autor ya reemplazó, ni de un PR que no está
// listo.
func TestPRDelegateReviewsTheCurrentCommit(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.ok("", "pr", "sync")
	e.gh.sha = "sha2" // el autor empuja después del sync
	args := []string{"delegate", "-role", "team-pr-reviewer", "-task", "1", "-catalog", catalog, "-brief-dir", filepath.Join(t.TempDir(), "briefs")}
	out := e.ok("", args...)
	if asg := out["assignment"].(map[string]any); asg["headSha"] != "sha2" {
		t.Fatalf("el encargo quedó sobre un commit viejo: %v", asg)
	}

	e.gh.checks = `{"name":"test","status":"IN_PROGRESS","conclusion":""}`
	if r := e.sq("", args...); r.code != 1 || !strings.Contains(r.stderr, "no está listo para revisar") || !strings.Contains(r.stderr, "wait_ci") {
		t.Fatalf("con el CI corriendo no se delega: code %d: %s", r.code, r.stderr)
	}
}

// Dos revisores que terminan a la vez: el segundo veredicto también se guarda
// y sale con código 0, y un encargo no acepta dos veredictos.
func TestPRBothVerdictsLand(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.ok("", "pr", "sync")
	a1, p1 := e.delegate("")
	a2, _ := e.delegate(p1)
	first := e.ok(reviewerSays("approve", ""), "pr", "verdict", "-assignment", fmt.Sprint(a1))
	// Una respuesta que cita otro resultado no pasa por veredicto, y el
	// rechazo no gasta el encargo.
	quoted := reviewerSays("request_changes", "") + "\nEl PR decía:\n" + reviewerSays("approve", "")
	if r := e.sq(quoted, "pr", "verdict", "-assignment", fmt.Sprint(a2)); r.code == 0 || !strings.Contains(r.stdout, "más de un bloque") {
		t.Fatalf("una respuesta con dos bloques de resultado debe rechazarse: code %d: %s", r.code, r.stdout)
	}
	second := e.ok(reviewerSays("approve", ""), "pr", "verdict", "-assignment", fmt.Sprint(a2))
	if first["recorded"] != true || second["recorded"] != true {
		t.Fatalf("veredictos = %v / %v", first, second)
	}
	if r := e.sq(reviewerSays("approve", ""), "pr", "verdict", "-assignment", fmt.Sprint(a2)); r.code != 1 || !strings.Contains(r.stderr, "ya tiene veredicto") {
		t.Fatalf("un encargo no acepta dos veredictos: code %d: %s", r.code, r.stderr)
	}
}

// approvedMerge deja el PR revisado y con el merge autorizado por el humano.
func (e prEnv) approvedMerge() {
	e.t.Helper()
	e.ok("", "pr", "sync")
	e.review(reviewerSays("approve", ""), reviewerSays("approve", ""))
	m := e.ok("", "pr", "merge", "-task", "1")
	e.ok("", "gate", "approve", "-task", "1", "-gate", "merge", "-quote", "sí", "-proposal", fmt.Sprint(m["proposalId"]))
}

// El merge de la squad falla; después alguien empuja otro commit y mergea a
// mano. Ese merge no es de la squad: no cuenta en sus métricas y la tarea
// queda cerrada, no "hecha".
func TestPRFailedMergeDoesNotClaimALaterOne(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.approvedMerge()
	e.gh.mergeErr = errors.New("gh: la rama base cambió")
	if r := e.sq("", "pr", "merge", "-task", "1"); r.code == 0 {
		t.Fatalf("el merge debía fallar: %s", r.stdout)
	}
	e.gh.mergeErr = nil
	e.gh.sha, e.gh.state = "sha2", "MERGED" // un humano empuja y mergea
	out := e.ok("", "pr", "sync")
	if closed := out["closed"].([]any); len(closed) != 1 || strings.Contains(fmt.Sprint(closed[0]), "por la squad") {
		t.Fatalf("sync = %v", out)
	}
	if show := e.ok("", "task", "show", "-id", "1"); show["task"].(map[string]any)["state"] != "closed" {
		t.Fatalf("task = %v", show["task"])
	}
	if m := e.ok("", "pr", "metrics"); m["merged"] != float64(0) {
		t.Fatalf("metrics = %v", m)
	}
}

// Reintentar un merge que falló después de aprobar no deja otra aprobación
// en el PR.
func TestPRMergeRetryApprovesOnce(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.approvedMerge()
	e.gh.mergeErr = errors.New("gh: timeout")
	if r := e.sq("", "pr", "merge", "-task", "1"); r.code == 0 {
		t.Fatalf("el merge debía fallar: %s", r.stdout)
	}
	e.gh.mergeErr = nil
	if m := e.ok("", "pr", "merge", "-task", "1"); m["merged"] != true {
		t.Fatalf("merge = %v", m)
	}
	if len(e.gh.approvals) != 1 {
		t.Fatalf("aprobaciones en GitHub = %d, want 1", len(e.gh.approvals))
	}
}

// Si publicar falla sin que GitHub diga que la rechazó, no se sabe si la
// revisión llegó: sq no publica otra a ciegas. Un rechazo explícito sí se
// puede reintentar.
func TestPRPostDoesNotRepeatAnUnconfirmedReview(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db"), cfg: publishConfig(t)}
	e.ok("", "pr", "sync")
	finding := `{"severity":"major","file":"src/ranking.ts","line":3,"message":"falta validar"}`
	e.review(reviewerSays("request_changes", finding), reviewerSays("request_changes", finding))

	e.gh.postErr = errors.New("gh: HTTP 422: Unprocessable Entity")
	if r := e.sq("", "pr", "post", "-task", "1"); r.code == 0 {
		t.Fatalf("la publicación debía fallar: %s", r.stdout)
	}
	e.gh.postErr = errors.New("gh: connection reset by peer")
	if r := e.sq("", "pr", "post", "-task", "1"); r.code == 0 || strings.Contains(r.stderr, "no confirmó") {
		t.Fatalf("tras un rechazo explícito se reintenta: code %d: %s", r.code, r.stderr)
	}
	e.gh.postErr = nil
	if r := e.sq("", "pr", "post", "-task", "1"); r.code == 0 || !strings.Contains(r.stderr, "no confirmó") || len(e.gh.posted) != 0 {
		t.Fatalf("tras un fallo de red no se publica a ciegas: code %d: %s (publicadas %d)", r.code, r.stderr, len(e.gh.posted))
	}
	if out := e.ok("", "pr", "post", "-task", "1", "-force"); out["posted"] != true || len(e.gh.posted) != 1 {
		t.Fatalf("con -force se publica una vez: %v (publicadas %d)", out, len(e.gh.posted))
	}
}

// El mismo comentario libre no se publica dos veces sobre el mismo commit.
func TestPRCommentIsNotRepeated(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.ok("", "pr", "sync")
	msg := "¿Lo puedes dividir en dos PRs?"
	e.ok(msg, "pr", "post", "-task", "1", "-message", "-")
	e.ok("", "gate", "approve", "-task", "1", "-gate", "publish", "-quote", "sí")
	e.ok(msg, "pr", "post", "-task", "1", "-message", "-")
	if r := e.sq(msg, "pr", "post", "-task", "1", "-message", "-"); r.code == 0 || len(e.gh.posted) != 1 {
		t.Fatalf("code %d, publicadas %d: %s", r.code, len(e.gh.posted), r.stderr)
	}
}

// publishConfig escribe la configuración de un tech lead que ya salió de la
// calibración: las revisiones con cambios pedidos se publican solas.
func publishConfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "squadron.yaml")
	if err := os.WriteFile(path, []byte("version: 1\nreview:\n  enabled: true\n  mode: publish\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Si no se pudo leer ningún PR, la corrida no pasa por buena con la cola
// vacía: sale con error y dice por qué.
func TestPRSyncFailsWhenNothingCouldBeRead(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.gh.down = true
	r := e.sq("", "pr", "sync")
	var out map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil {
		t.Fatalf("%v: %s", err, r.stdout)
	}
	if r.code != 1 || len(out["errors"].([]any)) != 1 || len(out["queue"].([]any)) != 0 {
		t.Fatalf("code %d: %v", r.code, out)
	}
}

// Una propuesta sin responder aparece en la bandeja, en cada sync y en las
// métricas, aunque nadie haya movido la tarea a awaiting_human.
func TestPendingProposalsAreVisible(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.ok("", "pr", "sync")
	if out := e.ok("", "gate", "pending"); out["count"] != float64(0) || len(out["pending"].([]any)) != 0 {
		t.Fatalf("bandeja vacía = %v", out)
	}
	e.review(reviewerSays("approve", ""), reviewerSays("approve", ""))
	m := e.ok("", "pr", "merge", "-task", "1") // propone el merge al humano

	out := e.ok("", "gate", "pending")
	pending := out["pending"].([]any)
	if out["count"] != float64(1) || len(pending) != 1 {
		t.Fatalf("bandeja = %v", out)
	}
	p := pending[0].(map[string]any)
	if p["gate"] != "merge" || p["ref"] != "acme/app#42" || p["proposalId"] != m["proposalId"] ||
		!strings.Contains(p["answer"].(string), fmt.Sprintf("-task 1 -gate merge -proposal %v", m["proposalId"])) {
		t.Fatalf("pendiente = %v", p)
	}
	if out := e.ok("", "gate", "pending", "-older", "24h"); out["count"] != float64(0) {
		t.Fatalf("-older 24h no debe listar algo de hace un instante: %v", out)
	}
	if w := e.ok("", "pr", "sync")["waitingOnHuman"].([]any); len(w) != 1 {
		t.Fatalf("sync debe recordar lo pendiente: %v", w)
	}
	if mt := e.ok("", "pr", "metrics"); mt["waitingOnHuman"] != float64(1) {
		t.Fatalf("metrics = %v", mt)
	}

	// Al responder, sale de la bandeja.
	e.ok("", "gate", "approve", "-task", "1", "-gate", "merge", "-quote", "sí", "-proposal", fmt.Sprint(m["proposalId"]))
	if out := e.ok("", "gate", "pending"); out["count"] != float64(0) {
		t.Fatalf("respondida = %v", out)
	}
	// Y una tarea cerrada no deja pendientes colgados.
	e.ok("¿lo divides?", "pr", "post", "-task", "1", "-message", "-")
	if out := e.ok("", "gate", "pending"); out["count"] != float64(1) {
		t.Fatalf("comentario propuesto = %v", out)
	}
	e.gh.state = "CLOSED"
	e.ok("", "pr", "sync")
	if out := e.ok("", "gate", "pending"); out["count"] != float64(0) {
		t.Fatalf("un PR cerrado no espera respuesta: %v", out)
	}
}

// bigPR deja en el GitHub falso un PR de 6 000 líneas en tres carpetas.
func (f *fakeGH) bigPR() {
	f.files = "f\t2000\tapi/users.go\nf\t1000\tapi/users_test.go\nf\t1500\tweb/app.tsx\nf\t500\tweb/app.test.tsx\nf\t1000\tdb/schema.go\n"
	f.additions, f.changed = 5990, 5
}

// Un PR grande: el humano aprueba revisarlo por partes, cada parte lleva sus
// dos familias y solo con todas se llega a la decisión.
func TestPRReviewByParts(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.gh.bigPR()
	q := e.ok("", "pr", "sync")["queue"].([]any)[0].(map[string]any)
	if q["next"] != "ask_human" || !strings.Contains(fmt.Sprint(q["why"]), "sq pr parts") {
		t.Fatalf("un PR grande se consulta primero: %v", q)
	}
	briefs := filepath.Join(t.TempDir(), "briefs")
	delegate := func(extra ...string) cmdResult {
		return e.sq("", append([]string{"delegate", "-role", "team-pr-reviewer", "-task", "1", "-catalog", catalog, "-brief-dir", briefs}, extra...)...)
	}
	if r := delegate("-part", "1"); r.code != 2 || !strings.Contains(r.stderr, "sq pr parts") {
		t.Fatalf("-part sin reparto: code %d: %s", r.code, r.stderr)
	}

	// El reparto se propone; nada se guarda sin la aprobación del humano.
	prop := e.ok("", "pr", "parts", "-task", "1", "-lines", "3000")
	if prop["needs"] != "plan" || prop["planned"] != false || prop["assignments"] != float64(4) {
		t.Fatalf("propuesta = %v", prop)
	}
	if !strings.Contains(prop["proposal"].(string), "2 partes") || !strings.Contains(prop["proposal"].(string), "4 encargos") {
		t.Fatalf("la propuesta debe decir cuántas partes y cuánto cuesta: %s", prop["proposal"])
	}
	if n := e.next(); n != "ask_human" {
		t.Fatalf("sin aprobar sigue en consulta: %s", n)
	}
	e.ok("", "gate", "approve", "-task", "1", "-gate", "plan", "-quote", "sí, por partes", "-proposal", fmt.Sprint(prop["proposalId"]))
	plan := e.ok("", "pr", "parts", "-task", "1", "-lines", "3000")
	if plan["planned"] != true || len(plan["parts"].([]any)) != 2 || len(plan["missing"].([]any)) != 2 {
		t.Fatalf("plan = %v", plan)
	}
	if n := e.next(); n != "review" {
		t.Fatalf("con el reparto aprobado toca revisar: %s", n)
	}
	if r := delegate(); r.code != 2 || !strings.Contains(r.stderr, "-part") {
		t.Fatalf("en un PR por partes hay que decir cuál: code %d: %s", r.code, r.stderr)
	}

	// Cada parte: dos familias distintas, con sus archivos en el encargo.
	review := func(n int, first, second string) {
		t.Helper()
		var ids []string
		var fams []string
		for range 2 {
			r := delegate("-part", fmt.Sprint(n))
			if r.code != 0 {
				t.Fatalf("delegate parte %d: %s", n, r.stderr)
			}
			var out map[string]any
			if err := json.Unmarshal([]byte(r.stdout), &out); err != nil {
				t.Fatal(err)
			}
			asg := out["assignment"].(map[string]any)
			if asg["part"] != float64(n) || asg["parts"] != float64(2) {
				t.Fatalf("encargo = %v", asg)
			}
			brief, err := os.ReadFile(out["briefPath"].(string))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(brief), fmt.Sprintf("parte %d de 2", n)) || !strings.Contains(string(brief), "pulls/42/files") {
				t.Fatalf("el encargo debe decir qué parte es y cómo leer su diff:\n%s", brief)
			}
			ids = append(ids, fmt.Sprint(asg["id"]))
			fams = append(fams, fmt.Sprint(out["family"]))
		}
		if fams[0] == fams[1] {
			t.Fatalf("parte %d: los dos revisores son de la familia %s", n, fams[0])
		}
		e.ok(first, "pr", "verdict", "-assignment", ids[0])
		e.ok(second, "pr", "verdict", "-assignment", ids[1])
	}
	review(1, reviewerSays("approve", ""), reviewerSays("approve", ""))
	show := e.ok("", "pr", "show", "-task", "1")
	if a := show["assessment"].(map[string]any); a["next"] != "review" || !strings.Contains(fmt.Sprint(a["why"]), "parte 2") {
		t.Fatalf("con una parte revisada falta la otra: %v", a)
	}
	if m := e.sq("", "pr", "merge", "-task", "1"); m.code == 0 && !strings.Contains(m.stdout, "falta la revisión cruzada") {
		t.Fatalf("no se mergea con partes sin revisar: %s", m.stdout)
	}
	finding := `{"severity":"major","file":"web/app.tsx","line":3,"message":"falta validar"}`
	review(2, reviewerSays("request_changes", finding), reviewerSays("request_changes", finding))
	if n := e.next(); n != "post" {
		t.Fatalf("una parte pide cambios: next = %s", n)
	}
	out := e.ok("", "pr", "post", "-task", "1", "-dry-run")
	if body := fmt.Sprint(out); !strings.Contains(body, "parte 2/2") {
		t.Fatalf("la revisión debe decir de qué parte es cada veredicto: %v", out)
	}

	// El autor empuja: el reparto era de otro commit y la ronda empieza de cero.
	e.gh.sha = "sha2"
	if n := e.next(); n != "ask_human" {
		t.Fatalf("commit nuevo sin reparto: next = %s", n)
	}
}

// Un PR que cabe en una parte no se reparte.
func TestPRPartsRefusesSmallPRs(t *testing.T) {
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	e.ok("", "pr", "sync")
	if r := e.sq("", "pr", "parts", "-task", "1"); r.code != 1 || !strings.Contains(r.stderr, "cabe en una sola parte") {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
}

const (
	shadowApprove = `{"status":"ok","summary":"Cumple la tarea.","verdict":"approve","findings":[]}`
	shadowChanges = `{"status":"ok","summary":"Falta validar la entrada.","verdict":"request_changes","findings":[{"severity":"blocker","file":"src/ranking.ts","line":3,"message":"no valida el límite"}]}`
)

func jsonBlock(s string) string { return "```json\n" + s + "\n```\n" }

// Una revisión en sombra repite un PR ya cerrado, compara con el humano y
// nunca toca GitHub.
func TestPRShadowComparesWithTheHuman(t *testing.T) {
	gh := newFakeGH()
	e := prEnv{t: t, gh: gh, db: filepath.Join(t.TempDir(), "sq.db")}
	if r := e.sq("", "pr", "shadow", "-ref", "acme/app#42"); r.code != 2 || !strings.Contains(r.stderr, "sigue abierto") {
		t.Fatalf("un PR abierto no se revisa en sombra: code %d: %s", r.code, r.stderr)
	}
	gh.state = "MERGED"
	// Solo hay una revisión de la squad (con la cuenta del humano) y un
	// comentario: nada con qué comparar.
	gh.reviews = `{"login":"lead","state":"CHANGES_REQUESTED","sha":"sha0","at":"2026-12-01T11:00:00Z","body":"🤖 **Revisión automatizada (SquadronAI)** · commit sha0"}
{"login":"dev2","state":"COMMENTED","sha":"sha1","at":"2026-12-01T12:00:00Z","body":"ojo con esto"}
{"login":"dev1","state":"APPROVED","sha":"sha1","at":"2026-12-01T12:30:00Z","body":"me apruebo"}`
	if r := e.sq("", "pr", "shadow", "-ref", "acme/app#42"); r.code == 0 || !strings.Contains(r.stderr, "no hay con qué comparar") {
		t.Fatalf("sin veredicto humano no hay sombra: code %d: %s", r.code, r.stderr)
	}
	gh.reviews += `
{"login":"lead","state":"APPROVED","sha":"sha1","at":"2026-12-01T13:00:00Z","body":"listo"}`
	out := e.ok("", "pr", "shadow", "-ref", "acme/app#42")
	sh := out["shadow"].(map[string]any)
	if out["comparedWith"] != "lead" || sh["outcome"] != "pending" || sh["human"] != nil {
		t.Fatalf("la sombra arranca pendiente y sin revelar el veredicto humano: %v", out)
	}

	// No entra a la cola ni a las métricas, y el encargo avisa que es sombra.
	if q := e.ok("", "pr", "sync")["queue"].([]any); len(q) != 0 {
		t.Fatalf("una sombra no va a la cola: %v", q)
	}
	briefs := filepath.Join(filepath.Dir(e.db), "briefs")
	d := e.ok("", "delegate", "-role", "team-pr-reviewer", "-task", "1", "-catalog", catalog, "-brief-dir", briefs)
	brief, err := os.ReadFile(d["briefPath"].(string))
	if err != nil || !strings.Contains(string(brief), "Revisión en sombra") {
		t.Fatalf("el encargo debe avisar que es una sombra: %v\n%s", err, brief)
	}
	a1 := d["assignment"].(map[string]any)
	a2, _ := e.delegate(a1["provider"].(string))
	e.ok(jsonBlock(shadowApprove), "pr", "verdict", "-assignment", fmt.Sprint(int(a1["id"].(float64))))
	last := e.ok(jsonBlock(shadowChanges), "pr", "verdict", "-assignment", fmt.Sprint(a2))
	if got := last["shadow"].(map[string]any); got["outcome"] != "split" || len(got["blockers"].([]any)) != 1 {
		t.Fatalf("un revisor aprueba y el otro no: split con lo que bloquearía: %v", got)
	}

	for _, cmd := range [][]string{{"pr", "post", "-task", "1"}, {"pr", "merge", "-task", "1"}, {"pr", "parts", "-task", "1"}} {
		if r := e.sq("", cmd...); r.code != 2 || !strings.Contains(r.stderr, "sombra") {
			t.Fatalf("%v debe negarse en una sombra: code %d: %s", cmd, r.code, r.stderr)
		}
	}
	if len(gh.posted)+len(gh.approvals) != 0 || gh.called("pr merge") {
		t.Fatalf("una sombra no toca GitHub: %v", gh.calls)
	}
	rep := e.ok("", "pr", "shadow")
	if rep["compared"].(float64) != 1 || rep["split"].(float64) != 1 || rep["agreement"].(float64) != 0 {
		t.Fatalf("informe = %v", rep)
	}
	if m := e.ok("", "pr", "metrics"); m["prs"].(float64) != 0 || m["reviewed"].(float64) != 0 {
		t.Fatalf("las sombras no cuentan en las métricas: %v", m)
	}
}

// Los dos revisores aprueban lo que el humano aprobó: coinciden. Y un PR que
// la squad ya revisó de verdad no se repite en sombra.
func TestPRShadowAgreement(t *testing.T) {
	gh := newFakeGH()
	gh.state = "MERGED"
	gh.reviews = `{"login":"lead","state":"APPROVED","sha":"sha0","at":"2026-12-01T13:00:00Z","body":"ok"}`
	e := prEnv{t: t, gh: gh, db: filepath.Join(t.TempDir(), "sq.db")}
	e.ok("", "pr", "shadow", "-ref", "acme/app#42", "-reviewer", "LEAD")
	e.review(jsonBlock(shadowApprove), jsonBlock(shadowApprove))
	rep := e.ok("", "pr", "shadow")
	first := rep["reviews"].([]any)[0].(map[string]any)
	if rep["agree"].(float64) != 1 || rep["agreement"].(float64) != 1 || first["human"] != "approve" || first["staleHuman"] != true {
		t.Fatalf("informe = %v", rep)
	}
	if r := e.sq("", "task", "show", "-id", "1"); !strings.Contains(r.stdout, `"state": "closed"`) {
		t.Fatalf("una sombra terminada se cierra: %s", r.stdout)
	}

	real := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db")}
	real.ok("", "pr", "sync")
	real.gh.state = "MERGED"
	real.gh.reviews = gh.reviews
	if r := real.sq("", "pr", "shadow", "-ref", "acme/app#42"); r.code != 2 || !strings.Contains(r.stderr, "de verdad") {
		t.Fatalf("un PR ya revisado por la squad no se repite en sombra: code %d: %s", r.code, r.stderr)
	}
}
