package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/BryanSuarez/squadron-ai/internal/gate"
	"github.com/BryanSuarez/squadron-ai/internal/github"
	"github.com/BryanSuarez/squadron-ai/internal/result"
	"github.com/BryanSuarez/squadron-ai/internal/review"
	"github.com/BryanSuarez/squadron-ai/internal/task"
)

func TestPullRequestSnapshotAndVerdicts(t *testing.T) {
	ctx := context.Background()
	s, path := open(t)
	tk, _, err := s.AddTask(ctx, task.KindPRReview, "acme/app#7", "feat: ranking", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PullRequest(ctx, tk.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	pr := github.PR{Repo: "acme/app", Number: 7, State: "OPEN", HeadSHA: "aaa", Files: []string{"a.go"},
		Checks: github.Checks{Total: 1, Passed: 1}}
	if err := s.SavePR(ctx, tk.ID, pr, "AI-1"); err != nil {
		t.Fatal(err)
	}
	pr.HeadSHA = "bbb" // el autor subió cambios: se reemplaza la foto
	if err := s.SavePR(ctx, tk.ID, pr, "AI-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddVerdict(ctx, tk.ID, review.Verdict{Round: 1, HeadSHA: "bbb", Provider: "codex", Model: "m",
		Verdict: review.RequestChanges, Summary: "falta un test",
		Findings: []result.Finding{{Severity: "major", File: "a.go", Line: 3, Message: "sin test"}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddPRAction(ctx, PRAction{TaskID: tk.ID, Round: 1, Action: ActionPosted, HeadSHA: "bbb"}); err != nil {
		t.Fatal(err)
	}
	s.Close()

	// Todo sobrevive a reabrir la base.
	s, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.PullRequest(ctx, tk.ID)
	if err != nil || got.PR.HeadSHA != "bbb" || got.Linked != "AI-1" || got.PR.Checks.State() != "green" {
		t.Fatalf("pr = %+v, err = %v", got, err)
	}
	vs, err := s.Verdicts(ctx, tk.ID)
	if err != nil || len(vs) != 1 || vs[0].Findings[0].Line != 3 {
		t.Fatalf("verdicts = %+v, err = %v", vs, err)
	}
	if spoke, err := s.SpokeOn(ctx, tk.ID, "bbb"); err != nil || !spoke {
		t.Fatalf("spoke on bbb = %v, err = %v", spoke, err)
	}
	if spoke, _ := s.SpokeOn(ctx, tk.ID, "ccc"); spoke {
		t.Fatal("un commit nuevo no debe contar como respondido")
	}
	open, err := s.OpenPRTasks(ctx)
	if err != nil || len(open) != 1 {
		t.Fatalf("open = %+v, err = %v", open, err)
	}
}

func TestLatestGateKeepsWhatTheHumanSaw(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	tk, _, _ := s.AddTask(ctx, task.KindPRReview, "acme/app#8", "fix", "acme/app")
	if d, err := s.LatestGate(ctx, tk.ID, gate.Publish); err != nil || d.Status != "" {
		t.Fatalf("d = %+v, err = %v", d, err)
	}
	first, err := s.ProposeGate(ctx, tk.ID, gate.Publish, "borrador 1")
	if err != nil {
		t.Fatal(err)
	}
	// Otra corrida reemplaza el borrador antes de que el humano conteste.
	second, err := s.ProposeGate(ctx, tk.ID, gate.Publish, "borrador 2")
	if err != nil {
		t.Fatal(err)
	}
	// El «sí» era para el borrador 1: no autoriza el 2.
	if err := s.DecideGate(ctx, tk.ID, gate.Publish, true, "sí, publícalo", first); !errors.Is(err, ErrStaleProposal) {
		t.Fatalf("err = %v, want ErrStaleProposal", err)
	}
	if err := s.DecideGate(ctx, tk.ID, gate.Publish, true, "sí, publícalo", second); err != nil {
		t.Fatal(err)
	}
	d, err := s.LatestGate(ctx, tk.ID, gate.Publish)
	if err != nil || d.Status != "approved" || d.Proposal != "borrador 2" || d.ProposalID != second {
		t.Fatalf("d = %+v, err = %v", d, err)
	}
	// Una propuesta nueva deja la decisión anterior sin efecto.
	third, _ := s.ProposeGate(ctx, tk.ID, gate.Publish, "borrador 3")
	if d, _ := s.LatestGate(ctx, tk.ID, gate.Publish); d.Status != "pending" || d.ProposalID != third {
		t.Fatalf("d = %+v", d)
	}
	// Otra compuerta no se mezcla.
	if d, _ := s.LatestGate(ctx, tk.ID, gate.Merge); d.Status != "" {
		t.Fatalf("merge = %+v", d)
	}
}

func TestClosedTasksLeaveTheQueue(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	tk, _, _ := s.AddTask(ctx, task.KindPRReview, "acme/app#9", "fix", "acme/app")
	if _, err := s.MoveTask(ctx, tk.ID, task.Closed, "mergeado en GitHub por dev1"); err != nil {
		t.Fatal(err)
	}
	open, err := s.OpenPRTasks(ctx)
	if err != nil || len(open) != 0 {
		t.Fatalf("open = %+v, err = %v", open, err)
	}
	since, err := s.PRTasksSince(ctx, time.Now().Add(-time.Hour))
	if err != nil || len(since) != 1 {
		t.Fatalf("since = %+v, err = %v", since, err)
	}
}

func TestAssignmentsAreSingleUse(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	tk, _, _ := s.AddTask(ctx, task.KindPRReview, "acme/app#10", "fix", "acme/app")
	a, err := s.AddAssignment(ctx, Assignment{TaskID: tk.ID, Provider: "codex", Model: "m", HeadSHA: "aaa"})
	if err != nil || a.ID == 0 {
		t.Fatalf("a = %+v, err = %v", a, err)
	}
	if _, err := s.UseAssignment(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UseAssignment(ctx, a.ID); err == nil {
		t.Fatal("un encargo no puede aportar dos veredictos")
	}
	if got, err := s.Assignment(ctx, a.ID); err != nil || !got.Used || got.HeadSHA != "aaa" {
		t.Fatalf("got = %+v, err = %v", got, err)
	}
	if _, err := s.Assignment(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestMigratesAV2DatabaseWithData(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "v2.db")
	// Una base de la fase 3: esquemas 1 y 2 con una tarea y una decisión.
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{schemaV1, schemaV2, "PRAGMA user_version = 2",
		`INSERT INTO tasks (kind, type, ref, title, repo, state, created_at, updated_at)
		 VALUES ('issue', 'report', 'AI-611', 'Spike', '', 'done', 1, 1)`,
		`INSERT INTO gates (task_id, gate, status, quote, created_at) VALUES (1, 'delivery', 'approved', 'si lo apruebo', 2)`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tk, err := s.Task(ctx, 1)
	if err != nil || tk.Ref != "AI-611" || tk.State != task.Done {
		t.Fatalf("tk = %+v, err = %v", tk, err)
	}
	gates, err := s.Gates(ctx, 1)
	if err != nil || len(gates) != 1 || gates[0].Quote != "si lo apruebo" || gates[0].ProposalID != 0 {
		t.Fatalf("gates = %+v, err = %v", gates, err)
	}
	// Las tablas nuevas existen y funcionan.
	if _, err := s.AddAssignment(ctx, Assignment{TaskID: 1, Provider: "codex", Model: "m", HeadSHA: "x"}); err != nil {
		t.Fatal(err)
	}
}
