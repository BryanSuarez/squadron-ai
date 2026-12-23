package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// linearBoard simula en Linear una tarea que se comenta y se mueve.
type linearBoard struct {
	state    string
	title    string
	mine     bool
	comments map[string]string // id → texto
	moveFail bool
}

func newLinearBoard(t *testing.T) *linearBoard {
	t.Helper()
	b := &linearBoard{state: "In Progress", mine: true, comments: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query     string
			Variables struct {
				ID    string
				Input struct{ ID, IssueID, Body, StateID string }
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		in := body.Variables.Input
		states := map[string]string{
			"In Progress": `{"id":"s2","name":"In Progress","type":"started","position":2}`,
			"Finished":    `{"id":"s3","name":"Finished","type":"started","position":3}`,
			"Testing":     `{"id":"s4","name":"Testing","type":"started","position":4}`,
		}
		switch {
		case strings.Contains(body.Query, "commentCreate"):
			b.comments[in.ID] = in.Body
			w.Write([]byte(`{"data":{"commentCreate":{"success":true,"comment":{"url":"https://linear.app/c"}}}}`))
		case strings.Contains(body.Query, "commentUpdate"):
			if _, ok := b.comments[body.Variables.ID]; !ok {
				w.Write([]byte(`{"errors":[{"message":"Entity not found: Comment"}]}`))
				return
			}
			b.comments[body.Variables.ID] = in.Body
			w.Write([]byte(`{"data":{"commentUpdate":{"success":true}}}`))
		case strings.Contains(body.Query, "comment("):
			if _, ok := b.comments[body.Variables.ID]; !ok {
				w.Write([]byte(`{"errors":[{"message":"Entity not found: Comment"}]}`))
				return
			}
			w.Write([]byte(`{"data":{"comment":{"url":"https://linear.app/c"}}}`))
		case strings.Contains(body.Query, "issueUpdate"):
			if b.moveFail {
				w.Write([]byte(`{"errors":[{"message":"Linear está caído"}]}`))
				return
			}
			b.state = map[string]string{"s3": "Finished"}[in.StateID]
			w.Write([]byte(`{"data":{"issueUpdate":{"success":true}}}`))
		case strings.Contains(body.Query, "comments(first"):
			title, _ := json.Marshal(b.title)
			w.Write([]byte(`{"data":{"issue":{"identifier":"AI-9","title":` + string(title) + `,"state":{"name":"` + b.state + `","type":"started"},"team":{"key":"AI"},"labels":{"nodes":[]},"comments":{"nodes":[]}}}}`))
		default:
			mine := "false"
			if b.mine {
				mine = "true"
			}
			w.Write([]byte(`{"data":{"issue":{"id":"i1","identifier":"AI-9","url":"https://linear.app/AI-9","assignee":{"isMe":` + mine + `},
"state":` + states[b.state] + `,"team":{"states":{"nodes":[` + states["In Progress"] + `,` + states["Finished"] + `,` + states["Testing"] + `]}}}}}`))
		}
	}))
	t.Cleanup(srv.Close)
	old := linearEndpoint
	linearEndpoint = srv.URL
	t.Cleanup(func() { linearEndpoint = old })
	t.Setenv("LINEAR_API_KEY", "lin_api_prueba")
	return b
}

// live es el comentario de avance; posts, los demás.
func (b *linearBoard) live() string {
	for _, body := range b.comments {
		if strings.Contains(body, "**Avance (SquadronAI)**") {
			return body
		}
	}
	return ""
}

func (b *linearBoard) posts() (out []string) {
	for _, body := range b.comments {
		if !strings.Contains(body, "**Avance (SquadronAI)**") {
			out = append(out, body)
		}
	}
	return out
}

// finishEnv deja una tarea del tipo dado con la entrega aprobada.
func finishEnv(t *testing.T, typ string, comments string) prEnv {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "squadron.yaml")
	if err := os.WriteFile(cfg, []byte("version: 1\nlinear:\n  comments: "+comments+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := prEnv{t: t, gh: newFakeGH(), db: filepath.Join(t.TempDir(), "sq.db"), cfg: cfg}
	if r := run(t, "", "task", "add", "-db", e.db, "-kind", "issue", "-ref", "AI-9", "-title", "X"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	e.ok("", "task", "classify", "-id", "1", "-type", typ, "-note", "prueba")
	return e
}

func (e prEnv) deliver() {
	e.t.Helper()
	e.ok("informe", "gate", "propose", "-task", "1", "-gate", "delivery")
	e.ok("", "gate", "approve", "-task", "1", "-gate", "delivery", "-quote", "sí")
}

func TestLinearFinishAsksThenCommentsAndMoves(t *testing.T) {
	b := newLinearBoard(t)
	e := finishEnv(t, "report", "ask")
	const summary = "**Qué se hizo:** se investigó el aviso de vencimiento."

	// Sin la entrega aprobada no se cierra nada.
	r := e.sq(summary, "linear", "finish", "-task", "1")
	if r.code == 0 || !strings.Contains(r.stdout, "no ha aprobado la entrega") {
		t.Fatalf("code %d: %s", r.code, r.stdout)
	}
	e.deliver()

	// El humano ve el texto exacto antes de que salga con su cuenta.
	out := e.ok(summary, "linear", "finish", "-task", "1")
	if out["needs"] != "publish" || !strings.Contains(out["proposal"].(string), summary) || !strings.Contains(out["next"].(string), "sq linear finish") {
		t.Fatalf("out = %v", out)
	}
	if len(b.comments) != 0 || b.state != "In Progress" {
		t.Fatalf("no debía escribir en Linear: %+v", b)
	}
	e.ok("", "gate", "approve", "-task", "1", "-gate", "publish", "-quote", "dale")

	// Si el cambio de estado falla, repetir no duplica el comentario.
	b.moveFail = true
	if r := e.sq(summary, "linear", "finish", "-task", "1"); r.code == 0 || !strings.Contains(r.stderr, "repite el comando") {
		t.Fatalf("code %d: %s", r.code, r.stderr)
	}
	b.moveFail = false
	out = e.ok(summary, "linear", "finish", "-task", "1")
	if out["moved"] != true || out["commented"] != false || out["state"] != "Finished" || b.state != "Finished" || len(b.comments) != 1 {
		t.Fatalf("out = %v, tablero = %+v", out, b)
	}

	// Otro texto es otra decisión: la aprobación anterior no lo autoriza.
	if out := e.ok(summary+" Y más.", "linear", "finish", "-task", "1"); out["needs"] != "publish" || len(b.comments) != 1 {
		t.Fatalf("out = %v", out)
	}
}

func TestLinearFinishRespectsTheBoard(t *testing.T) {
	b := newLinearBoard(t)
	e := finishEnv(t, "report", "auto")
	e.deliver()
	const summary = "Qué se hizo: un informe."

	b.mine = false
	if r := e.sq(summary, "linear", "finish", "-task", "1"); r.code == 0 || !strings.Contains(r.stderr, "no está asignada a ti") {
		t.Fatalf("una tarea ajena no se toca; code %d: %s", r.code, r.stderr)
	}
	b.mine = true

	out := e.ok(summary, "linear", "finish", "-task", "1", "-dry-run")
	if out["dryRun"] != true || out["moves"] != true || len(b.comments) != 0 || b.state != "In Progress" {
		t.Fatalf("dry-run escribió algo: %v, %+v", out, b)
	}

	b.state = "Testing" // QA ya la tomó: se comenta, pero no se devuelve
	out = e.ok(summary, "linear", "finish", "-task", "1")
	if out["commented"] != true || out["moved"] != false || b.state != "Testing" || !strings.Contains(out["note"].(string), "Testing") {
		t.Fatalf("out = %v, tablero = %+v", out, b)
	}
}

func TestLinearFinishChecksThePRs(t *testing.T) {
	b := newLinearBoard(t)
	e := finishEnv(t, "code", "auto")
	e.deliver()
	const summary = "**Qué se hizo:** x\n**Cómo probarlo:** y\n**Dónde probarlo:** z"
	pr := []string{"linear", "finish", "-task", "1", "-pr", "acme/app#42"}
	red := `{"name":"test","status":"COMPLETED","conclusion":"FAILURE"}`

	for _, c := range []struct {
		name, stdin, state, checks, want string
		args                             []string
	}{
		{"sin PR", summary, "OPEN", e.gh.checks, "indica sus PRs", pr[:4]},
		{"CI en rojo", summary, "OPEN", red, "checks en rojo", pr},
		{"cerrado sin mergear", summary, "CLOSED", e.gh.checks, "se cerró sin mergear", pr},
		{"sin decir cómo probarlo", "Qué se hizo: x", "OPEN", e.gh.checks, "«Cómo probarlo», «Dónde probarlo»", pr},
		{"demasiado largo", summary + strings.Repeat("a", maxSummary), "OPEN", e.gh.checks, "tope 2000", pr},
	} {
		e.gh.state, e.gh.checks = c.state, c.checks
		if r := e.sq(c.stdin, c.args...); r.code == 0 || !strings.Contains(r.stdout, c.want) {
			t.Errorf("%s: code %d: %s %s", c.name, r.code, r.stdout, r.stderr)
		}
	}
	if len(b.comments) != 0 || b.state != "In Progress" {
		t.Fatalf("no debía escribir en Linear: %+v", b)
	}

	e.gh.state, e.gh.checks = "MERGED", red // ya mergeado: su CI no cambia nada
	if out := e.ok(summary, pr...); out["moved"] != true {
		t.Fatalf("out = %v", out)
	}
	for _, body := range b.comments {
		if !strings.Contains(body, "[acme/app#42](https://github.com/acme/app/pull/42)") {
			t.Fatalf("el comentario enlaza el PR: %s", body)
		}
	}
}

// Cerrar la tarea en sq exige que el equipo la vea terminada en Linear. Pasó
// con AI-947: la squad dijo que había terminado y seguía en In Progress.
func TestDoneNeedsTheTaskClosedInLinear(t *testing.T) {
	b := newLinearBoard(t)
	e := finishEnv(t, "report", "auto")
	e.ok("", "task", "move", "-id", "1", "-to", "analyzing")
	e.ok("qué se pide", "gate", "propose", "-task", "1", "-gate", "understanding")
	e.ok("", "gate", "approve", "-task", "1", "-gate", "understanding", "-quote", "sí")
	e.ok("", "task", "move", "-id", "1", "-to", "awaiting_human")
	e.deliver()

	for _, to := range []string{"done", "closed"} {
		if r := e.sq("", "task", "move", "-id", "1", "-to", to); r.code == 0 || !strings.Contains(r.stderr, "sq linear finish -task 1") {
			t.Fatalf("%s con la tarea abierta en Linear; code %d: %s", to, r.code, r.stderr)
		}
	}
	// Con comments: auto, un solo comando comenta y mueve, sin otra pregunta.
	out := e.ok("Qué se hizo: un informe.", "linear", "finish", "-task", "1")
	if out["moved"] != true || out["taskState"] != "done" || len(b.comments) != 1 {
		t.Fatalf("out = %v", out)
	}
}

// Cancelar una tarea sin entrega, o no usar Linear, no exige cerrarla ahí.
func TestClosingWithoutDeliveryDoesNotAskLinear(t *testing.T) {
	newLinearBoard(t)
	e := finishEnv(t, "report", "auto")
	e.ok("", "task", "move", "-id", "1", "-to", "closed")

	e = finishEnv(t, "report", "auto")
	e.deliver()
	t.Setenv("LINEAR_API_KEY", "")
	e.ok("", "task", "move", "-id", "1", "-to", "closed")
}
