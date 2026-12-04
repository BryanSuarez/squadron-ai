package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGH simula a gh con un PR que el autor puede ir cambiando.
type fakeGH struct {
	state, sha, checks string
	calls              []string
	posted             []string // cuerpo JSON de cada revisión publicada
}

func newFakeGH() *fakeGH {
	return &fakeGH{state: "OPEN", sha: "sha1", checks: `{"name":"test","status":"COMPLETED","conclusion":"SUCCESS"}`}
}

func (f *fakeGH) run(_ context.Context, stdin []byte, _ []string, args ...string) ([]byte, error) {
	joined := strings.Join(args, " ")
	f.calls = append(f.calls, joined)
	switch {
	case strings.HasPrefix(joined, "search prs"):
		return []byte(`[{"number":42,"title":"feat(hunting): ranking (AI-640)","repository":{"nameWithOwner":"acme/app"}}]`), nil
	case strings.HasPrefix(joined, "pr view 42"):
		return []byte(fmt.Sprintf(`{"number":42,"title":"feat(hunting): ranking (AI-640)","url":"https://github.com/acme/app/pull/42",
			"author":{"login":"dev1"},"body":"","state":%q,"isDraft":false,"headRefName":"feature/ai-640","headRefOid":%q,
			"baseRefName":"main","additions":90,"deletions":10,"changedFiles":2,"mergeable":"MERGEABLE",
			"mergedBy":null,"createdAt":"2026-12-01T10:00:00Z","updatedAt":"2026-12-02T10:00:00Z",
			"statusCheckRollup":[%s]}`, f.state, f.sha, f.checks)), nil
	case strings.HasPrefix(joined, "api --paginate"):
		return []byte("src/ranking.ts\nsrc/ranking.test.ts\n"), nil
	case strings.HasPrefix(joined, "api --method POST"):
		f.posted = append(f.posted, string(stdin))
		return []byte(`{}`), nil
	}
	return []byte(""), nil // pr review --approve, pr merge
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
	t  *testing.T
	gh *fakeGH
	db string
}

func (e prEnv) sq(stdin string, args ...string) cmdResult {
	e.t.Helper()
	var out, errOut bytes.Buffer
	args = append(args, "-config", exampleConfig, "-db", e.db)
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

	// 2. Revisión cruzada: con un solo proveedor no alcanza.
	blocker := `{"severity":"blocker","file":"src/ranking.ts","line":12,"message":"Divide por cero si no hay candidatos."}`
	v := e.ok(reviewerSays("request_changes", blocker), "pr", "verdict", "-task", "1", "-provider", "codex", "-model", "gpt-6.2-sol")
	if v["assessment"].(map[string]any)["next"] != "review" {
		t.Fatalf("con un revisor: %v", v["assessment"])
	}
	e.ok(reviewerSays("request_changes", ""), "pr", "verdict", "-task", "1", "-provider", "claudeAgent", "-model", "claude-opus-5-5")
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
	e.ok("", "gate", "approve", "-task", "1", "-gate", "publish", "-quote", "sí, publícalo")
	post = e.ok("", "pr", "post", "-task", "1")
	if post["posted"] != true || post["inlineComments"] != float64(1) {
		t.Fatalf("post = %v", post)
	}
	if body := e.gh.posted[0]; !strings.Contains(body, `"event":"REQUEST_CHANGES"`) || !strings.Contains(body, `"commit_id":"sha1"`) {
		t.Fatalf("revisión publicada: %s", body)
	}
	// La misma ronda no se publica dos veces y ahora le toca al autor.
	if r := e.sq("", "pr", "post", "-task", "1"); r.code == 0 || !strings.Contains(r.stderr, "ya se publicó") {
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
	e.ok(reviewerSays("approve", ""), "pr", "verdict", "-task", "1", "-provider", "codex", "-model", "gpt-6.2-sol")
	e.ok(reviewerSays("approve", `{"severity":"nit","file":"src/ranking.ts","line":3,"message":"Nombre poco claro."}`),
		"pr", "verdict", "-task", "1", "-provider", "claudeAgent", "-model", "claude-opus-5-5")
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
	e.ok("", "gate", "approve", "-task", "1", "-gate", "merge", "-quote", "dale, mergea")
	merge = e.ok("", "pr", "merge", "-task", "1")
	if merge["merged"] != true || merge["approvedByHuman"] != true {
		t.Fatalf("merge = %v", merge)
	}
	if !e.gh.called("pr review 42 -R acme/app --approve") || !e.gh.called("pr merge 42 -R acme/app --squash --match-head-commit sha2") {
		t.Fatalf("calls = %v", e.gh.calls)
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
	e.ok(reviewerSays("approve", ""), "pr", "verdict", "-task", "1", "-provider", "codex", "-model", "m")
	e.ok(reviewerSays("approve", ""), "pr", "verdict", "-task", "1", "-provider", "claudeAgent", "-model", "m")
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
	if r := e.sq(bad, "pr", "verdict", "-task", "1", "-provider", "codex", "-model", "m"); r.code != 1 || !strings.Contains(r.stdout, `"valid": false`) {
		t.Fatalf("code %d: %s", r.code, r.stdout)
	}
	// Un revisor bloqueado no cuenta como veredicto.
	blocked := "```json\n{\"status\":\"blocked\",\"summary\":\"no pude correr las pruebas\",\"risks\":[\"falta .env\"]}\n```"
	if r := e.sq(blocked, "pr", "verdict", "-task", "1", "-provider", "codex", "-model", "m"); r.code != 1 || !strings.Contains(r.stdout, `"recorded": false`) {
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
