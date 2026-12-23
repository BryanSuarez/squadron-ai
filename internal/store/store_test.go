package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/BryanSuarez/squadron-ai/internal/task"
	"github.com/BryanSuarez/squadron-ai/internal/usage"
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

// Varios procesos sq abren la base a la vez (revisores que terminan juntos,
// tareas programadas): ninguno puede fallar con "database is locked" ni
// repetir una migración.
func TestConcurrentProcessesShareTheDatabase(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "sq.db")
	const procs, moves = 8, 6
	errs := make(chan error, procs)
	for p := 0; p < procs; p++ {
		go func(p int) {
			// Cada goroutine abre su propia conexión, como un proceso aparte,
			// sobre una base que aún no existe: todas intentan migrarla.
			s, err := Open(ctx, path)
			if err != nil {
				errs <- fmt.Errorf("open: %w", err)
				return
			}
			defer s.Close()
			tk, _, err := s.AddTask(ctx, task.KindIssue, fmt.Sprintf("AI-%d", p), "t", "")
			if err != nil {
				errs <- fmt.Errorf("add: %w", err)
				return
			}
			for i := 0; i < moves; i++ {
				to := task.Analyzing
				if i%2 == 1 {
					to = task.AwaitingHuman
				}
				if _, err := s.MoveTask(ctx, tk.ID, to, "ida y vuelta"); err != nil {
					errs <- fmt.Errorf("move %d: %w", i, err)
					return
				}
			}
			errs <- nil
		}(p)
	}
	for p := 0; p < procs; p++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}

// Una base escrita por una versión más nueva no se toca: un binario viejo
// escribiría sin las reglas nuevas.
func TestOpenRefusesANewerDatabase(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "sq.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", len(migrations)+1)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(ctx, path); !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("err = %v, want ErrNewerSchema", err)
	}
}

// Mover una tarea al estado en el que ya está no falla ni deja un evento:
// pasa cuando dos procesos la mueven a la vez.
func TestMoveTaskToTheSameStateIsANoOp(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "sq.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tk, _, err := s.AddTask(ctx, task.KindPRReview, "acme/app#1", "t", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.MoveTask(ctx, tk.ID, task.Reviewing, "primero"); err != nil {
		t.Fatal(err)
	}
	got, err := s.MoveTask(ctx, tk.ID, task.Reviewing, "segundo, a la vez")
	if err != nil || got.State != task.Reviewing {
		t.Fatalf("state = %v, err = %v", got.State, err)
	}
	var events int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE task_id = ?`, tk.ID).Scan(&events); err != nil || events != 1 {
		t.Fatalf("eventos = %d, err = %v", events, err)
	}
}

// Backup deja una copia que se puede abrir y tiene los datos; no pisa otra.
func TestBackup(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := Open(ctx, filepath.Join(dir, "sq.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, _, err := s.AddTask(ctx, task.KindIssue, "AI-1", "t", ""); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "copia.db")
	if err := s.Backup(ctx, dest); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(dest); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("la copia debe quedar privada: %v %v", info, err)
	}
	c, err := Open(ctx, dest)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.TaskByRef(ctx, "AI-1"); err != nil {
		t.Fatalf("la copia no tiene la tarea: %v", err)
	}
	if err := s.Backup(ctx, dest); err == nil {
		t.Fatal("un respaldo no debe pisar otro")
	}
	if err := Health(ctx, dest); err != nil {
		t.Fatalf("la copia debe estar sana: %v", err)
	}
}

// Al abrir una base de una versión anterior queda una copia de cómo estaba.
func TestOpenBacksUpBeforeMigrating(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "sq.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AddTask(ctx, task.KindIssue, "AI-1", "t", ""); err != nil {
		t.Fatal(err)
	}
	// Se simula una base de la versión anterior: sin las tablas de la
	// última migración y con su número de versión.
	prev := len(migrations) - 1
	for _, stmt := range []string{"DROP TABLE progress", "DROP TABLE cross_reviews", "DROP TABLE criteria", fmt.Sprintf("PRAGMA user_version = %d", prev)} {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	if s, err = Open(ctx, path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	backup := fmt.Sprintf("%s.antes-de-v%d", path, len(migrations))
	if err := Health(ctx, backup); err != nil {
		t.Fatalf("debía quedar una copia sana de antes de migrar: %v", err)
	}
	if _, err := s.TaskByRef(ctx, "AI-1"); err != nil {
		t.Fatalf("la base migrada perdió la tarea: %v", err)
	}
}

// Un hilo al que un escaneo anterior le cobró la tarea por error deja de
// contar cuando el registro se vuelve a leer; lo de otros registros queda.
func TestReplaceUsageDropsWhatNoLongerCounts(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	lead := func(path string, in int64) usage.Record {
		return usage.Record{Source: path + usage.LeadSource + "AI-1#m", Provider: "claudeAgent", Model: "m",
			Role: usage.LeadRole, Ref: "AI-1", InputTokens: in, StartedAt: time.UnixMilli(1), FinishedAt: time.UnixMilli(2)}
	}
	if err := s.SaveUsage(ctx, []usage.Record{lead("/mira.jsonl", 2000000), lead("/dirige.jsonl", 10), lead("/viejo.jsonl", 5)}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceUsage(ctx, []string{"/mira.jsonl", "/dirige.jsonl"}, []usage.Record{lead("/dirige.jsonl", 30)}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Usage(ctx, "AI-1")
	if err != nil || len(rows) != 1 || rows[0].InputTokens != 35 || rows[0].Runs != 2 {
		t.Fatalf("rows = %+v, err = %v", rows, err)
	}
}

// Un consumo guardado sin tarea la toma cuando un escaneo posterior la conoce.
func TestSaveUsageLearnsTheTask(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	rec := usage.Record{Source: "/a.jsonl", Provider: "claudeAgent", Model: "m", Role: "data-analyst", InputTokens: 7}
	for _, ref := range []string{"", "AI-1"} {
		rec.Ref = ref
		if err := s.SaveUsage(ctx, []usage.Record{rec}); err != nil {
			t.Fatal(err)
		}
	}
	if rows, err := s.Usage(ctx, "AI-1"); err != nil || len(rows) != 1 || rows[0].InputTokens != 7 {
		t.Fatalf("rows = %+v, err = %v", rows, err)
	}
}
