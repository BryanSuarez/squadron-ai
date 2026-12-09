// Package store guarda el estado de la squad en SQLite, para que cualquier
// tarea pueda retomarse donde quedó si algo se cae.
package store

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // driver en Go puro: no necesita cgo

	"github.com/BryanSuarez/squadron-ai/internal/task"
)

// Cada versión del esquema se agrega al final; nunca se edita una ya publicada.
//
//go:embed schema.sql
var schemaV1 string

//go:embed schema_v2.sql
var schemaV2 string

//go:embed schema_v3.sql
var schemaV3 string

//go:embed schema_v4.sql
var schemaV4 string

//go:embed schema_v5.sql
var schemaV5 string

//go:embed schema_v6.sql
var schemaV6 string

var migrations = []string{schemaV1, schemaV2, schemaV3, schemaV4, schemaV5, schemaV6}

var ErrNotFound = errors.New("no existe")

type Store struct {
	db  *sql.DB
	now func() time.Time // reemplazable en pruebas
}

// Open abre (o crea) la base y aplica las migraciones pendientes.
func Open(ctx context.Context, path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, now: time.Now}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrar %s: %w", path, err)
	}
	// La base guarda tareas, citas del humano y revisiones: solo para el
	// dueño. SQLite la crea con la umask; se cierra aunque ya existiera.
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if info, err := os.Stat(p); err == nil && info.Mode().Perm()&0o077 != 0 {
			if err := os.Chmod(p, 0o600); err != nil {
				db.Close()
				return nil, fmt.Errorf("dejar privada %s: %w", p, err)
			}
		}
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate(ctx context.Context) error {
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	for i := version; i < len(migrations); i++ {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("versión %d: %w", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

type Task struct {
	ID        int64      `json:"id"`
	Kind      task.Kind  `json:"kind"`
	Type      string     `json:"type,omitempty"` // tipo de entregable: report, code, bug…
	Ref       string     `json:"ref"`
	Title     string     `json:"title"`
	Repo      string     `json:"repo,omitempty"`
	State     task.State `json:"state"`
	CreatedAt time.Time  `json:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt"`
}

// AddTask es idempotente por ref: si la tarea ya existe, la devuelve tal
// cual. Así el sondeo de Linear o GitHub puede repetirse sin duplicar.
func (s *Store) AddTask(ctx context.Context, kind task.Kind, ref, title, repo string) (Task, bool, error) {
	now := s.now().UnixMilli()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO tasks (kind, ref, title, repo, state, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (ref) DO NOTHING`,
		kind, ref, title, repo, task.Queued, now, now)
	if err != nil {
		return Task{}, false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Task{}, false, err
	}
	t, err := s.taskBy(ctx, s.db, "ref = ?", ref)
	return t, n == 1, err
}

// TaskByRef busca una tarea por su referencia (AI-611 u owner/repo#45).
func (s *Store) TaskByRef(ctx context.Context, ref string) (Task, error) {
	return s.taskBy(ctx, s.db, "ref = ?", ref)
}

func (s *Store) Task(ctx context.Context, id int64) (Task, error) {
	return s.taskBy(ctx, s.db, "id = ?", id)
}

// ListTasks devuelve las tareas abiertas, o todas si all es true.
func (s *Store) ListTasks(ctx context.Context, all bool) ([]Task, error) {
	query := taskSelect
	if !all {
		query += ` WHERE state NOT IN ('done', 'failed', 'closed')`
	}
	rows, err := s.db.QueryContext(ctx, query+` ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tasks []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

// MoveTask cambia el estado validando el flujo y deja el evento, todo en
// una sola transacción.
func (s *Store) MoveTask(ctx context.Context, id int64, to task.State, note string) (Task, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback() // no hace nada si ya hubo Commit

	t, err := s.taskBy(ctx, tx, "id = ?", id)
	if err != nil {
		return Task{}, err
	}
	if err := task.CanTransition(t.State, to); err != nil {
		return Task{}, fmt.Errorf("tarea %d: %w", id, err)
	}
	now := s.now()
	if _, err := tx.ExecContext(ctx, `UPDATE tasks SET state = ?, updated_at = ? WHERE id = ?`, to, now.UnixMilli(), id); err != nil {
		return Task{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO events (task_id, from_state, to_state, note, created_at) VALUES (?, ?, ?, ?, ?)`,
		id, t.State, to, note, now.UnixMilli()); err != nil {
		return Task{}, err
	}
	if err := tx.Commit(); err != nil {
		return Task{}, err
	}
	t.State, t.UpdatedAt = to, time.UnixMilli(now.UnixMilli())
	return t, nil
}

type Event struct {
	From      task.State `json:"from"`
	To        task.State `json:"to"`
	Note      string     `json:"note,omitempty"`
	CreatedAt time.Time  `json:"createdAt"`
}

func (s *Store) Events(ctx context.Context, taskID int64) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT from_state, to_state, note, created_at FROM events WHERE task_id = ? ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []Event
	for rows.Next() {
		var e Event
		var at int64
		if err := rows.Scan(&e.From, &e.To, &e.Note, &at); err != nil {
			return nil, err
		}
		e.CreatedAt = time.UnixMilli(at)
		events = append(events, e)
	}
	return events, rows.Err()
}

type Step struct {
	TaskID   int64         `json:"taskId"`
	Role     string        `json:"role"`
	Provider string        `json:"provider"`
	Model    string        `json:"model"`
	Status   string        `json:"status"`
	CostUSD  float64       `json:"costUsd"`
	Duration time.Duration `json:"durationMs"`
	Summary  string        `json:"summary,omitempty"`
}

var stepStatuses = map[string]bool{"ok": true, "rejected": true, "failed": true}

func (s *Store) RecordStep(ctx context.Context, st Step) (int64, error) {
	if !stepStatuses[st.Status] {
		return 0, fmt.Errorf("estado de paso %q: se espera ok, rejected o failed", st.Status)
	}
	if _, err := s.Task(ctx, st.TaskID); err != nil {
		return 0, err
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO steps (task_id, role, provider, model, status, cost_usd, duration_ms, summary, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		st.TaskID, st.Role, st.Provider, st.Model, st.Status, st.CostUSD, st.Duration.Milliseconds(), st.Summary, s.now().UnixMilli())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// TaskCost suma lo gastado en modelos por una tarea; la política lo compara
// con el tope.
func (s *Store) TaskCost(ctx context.Context, taskID int64) (float64, error) {
	var total float64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(cost_usd), 0) FROM steps WHERE task_id = ?`, taskID).Scan(&total)
	return total, err
}

// querier permite usar la misma consulta dentro o fuera de una transacción.
type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

const taskSelect = `SELECT id, kind, type, ref, title, repo, state, created_at, updated_at FROM tasks`

func (s *Store) taskBy(ctx context.Context, q querier, where string, arg any) (Task, error) {
	t, err := scanTask(q.QueryRowContext(ctx, taskSelect+" WHERE "+where, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, fmt.Errorf("tarea %v: %w", arg, ErrNotFound)
	}
	return t, err
}

type scanner interface{ Scan(dest ...any) error }

func scanTask(row scanner) (Task, error) {
	var t Task
	var created, updated int64
	if err := row.Scan(&t.ID, &t.Kind, &t.Type, &t.Ref, &t.Title, &t.Repo, &t.State, &created, &updated); err != nil {
		return Task{}, err
	}
	t.CreatedAt, t.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
	return t, nil
}
