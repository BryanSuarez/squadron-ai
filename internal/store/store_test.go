package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/BryanSuarez/squadron-ai/internal/task"
)

func open(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "squadron.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

func TestAddTaskIsIdempotent(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	first, created, err := s.AddTask(ctx, task.KindIssue, "AI-123", "Exportar reporte", "api")
	if err != nil || !created {
		t.Fatalf("created = %v, err = %v", created, err)
	}
	again, created, err := s.AddTask(ctx, task.KindIssue, "AI-123", "Otro título", "")
	if err != nil || created {
		t.Fatalf("created = %v, err = %v", created, err)
	}
	if again.ID != first.ID || again.Title != "Exportar reporte" || again.State != task.Queued {
		t.Fatalf("got %+v, want %+v", again, first)
	}
}

func TestMoveTaskValidatesAndKeepsHistory(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	tk, _, _ := s.AddTask(ctx, task.KindPRReview, "BryanSuarez/app#7", "Arreglar login", "app")

	if _, err := s.MoveTask(ctx, tk.ID, task.Done, ""); err == nil {
		t.Fatal("no debería saltar de queued a done")
	}
	if _, err := s.MoveTask(ctx, tk.ID, task.Reviewing, "pedido de revisión"); err != nil {
		t.Fatal(err)
	}
	moved, err := s.MoveTask(ctx, tk.ID, task.Done, "squash and merge")
	if err != nil || moved.State != task.Done {
		t.Fatalf("moved = %+v, err = %v", moved, err)
	}
	events, err := s.Events(ctx, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[1].From != task.Reviewing || events[1].Note != "squash and merge" {
		t.Fatalf("events = %+v", events)
	}

	openTasks, _ := s.ListTasks(ctx, false)
	all, _ := s.ListTasks(ctx, true)
	if len(openTasks) != 0 || len(all) != 1 {
		t.Fatalf("abiertas = %d, todas = %d", len(openTasks), len(all))
	}
}

func TestStepsAndCost(t *testing.T) {
	ctx := context.Background()
	s, _ := open(t)
	tk, _, _ := s.AddTask(ctx, task.KindIssue, "AI-9", "x", "")
	for _, cost := range []float64{0.25, 1.5} {
		if _, err := s.RecordStep(ctx, Step{TaskID: tk.ID, Role: "developer", Provider: "codex", Model: "gpt-6.2-sol", Status: "ok", CostUSD: cost, Duration: 3 * time.Second}); err != nil {
			t.Fatal(err)
		}
	}
	if total, err := s.TaskCost(ctx, tk.ID); err != nil || total != 1.75 {
		t.Fatalf("total = %v, err = %v", total, err)
	}
	if _, err := s.RecordStep(ctx, Step{TaskID: tk.ID, Status: "más o menos"}); err == nil {
		t.Fatal("se esperaba error por estado inválido")
	}
	if _, err := s.RecordStep(ctx, Step{TaskID: 999, Status: "ok"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestReopenKeepsData(t *testing.T) {
	ctx := context.Background()
	s, path := open(t)
	tk, _, _ := s.AddTask(ctx, task.KindIssue, "AI-1", "x", "")
	s.Close()

	again, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if got, err := again.Task(ctx, tk.ID); err != nil || got.Ref != "AI-1" {
		t.Fatalf("got %+v, err = %v", got, err)
	}
}

func TestOpenKeepsTheDatabasePrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sq.db")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("permisos = %04o, want 0600", perm)
	}
}
