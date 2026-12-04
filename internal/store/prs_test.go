package store

import (
	"context"
	"errors"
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
	if err := s.AddPRAction(ctx, PRAction{TaskID: tk.ID, Round: 1, Action: ActionPosted}); err != nil {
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
	if round, err := s.PostedRound(ctx, tk.ID); err != nil || round != 1 {
		t.Fatalf("posted round = %d, err = %v", round, err)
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
	if err := s.ProposeGate(ctx, tk.ID, gate.Publish, "borrador 1"); err != nil {
		t.Fatal(err)
	}
	if err := s.DecideGate(ctx, tk.ID, gate.Publish, true, "sí, publícalo"); err != nil {
		t.Fatal(err)
	}
	d, err := s.LatestGate(ctx, tk.ID, gate.Publish)
	if err != nil || d.Status != "approved" || d.Proposal != "borrador 1" {
		t.Fatalf("d = %+v, err = %v", d, err)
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
