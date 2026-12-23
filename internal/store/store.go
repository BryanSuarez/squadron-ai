// Package store guarda el estado de la squad en SQLite, para que cualquier
// tarea pueda retomarse donde quedó si algo se cae.
package store

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // driver en Go puro: no necesita cgo

	"github.com/BryanSuarez/squadron-ai/internal/task"
	"github.com/BryanSuarez/squadron-ai/internal/usage"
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

//go:embed schema_v7.sql
var schemaV7 string

//go:embed schema_v8.sql
var schemaV8 string

//go:embed schema_v9.sql
var schemaV9 string

var migrations = []string{schemaV1, schemaV2, schemaV3, schemaV4, schemaV5, schemaV6, schemaV7, schemaV8, schemaV9}

var ErrNotFound = errors.New("no existe")

type Store struct {
	db   *sql.DB
	now  func() time.Time // reemplazable en pruebas
	path string
}

// Open abre (o crea) la base y aplica las migraciones pendientes.
func Open(ctx context.Context, path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// _txlock=immediate: cada transacción toma el bloqueo de escritura al
	// empezar. Con el modo por defecto, una transacción que lee y luego
	// escribe falla al instante con "database is locked" si otro proceso sq
	// escribió en medio, porque busy_timeout no cubre ese ascenso; y varios sq
	// corren a la vez (revisores que terminan juntos, tareas programadas).
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, now: time.Now, path: path}
	// La primera operación abre la conexión y pasa la base a WAL, y ese
	// cambio no espera el busy_timeout: si otro sq está abriendo la misma
	// base en ese instante, responde "locked" de inmediato. Se reintenta un
	// momento en vez de fallar.
	err = s.migrate(ctx)
	for wait := 10 * time.Millisecond; err != nil && isBusy(err) && wait < 2*time.Second; wait *= 2 {
		select {
		case <-ctx.Done():
			db.Close()
			return nil, ctx.Err()
		case <-time.After(wait):
		}
		err = s.migrate(ctx)
	}
	if err != nil {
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

// Backup deja en dest una copia consistente de la base, aunque otros
// procesos sq estén escribiendo (VACUUM INTO toma una foto). dest no debe
// existir.
func (s *Store) Backup(ctx context.Context, dest string) error {
	if _, err := os.Lstat(dest); err == nil {
		return fmt.Errorf("%s ya existe: un respaldo no pisa otro", dest)
	}
	if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", dest); err != nil {
		return err
	}
	return os.Chmod(dest, 0o600)
}

// isBusy indica que SQLite no pudo tomar un bloqueo que otro proceso tiene.
func isBusy(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "SQLITE_BUSY") || strings.Contains(msg, "database is locked")
}

// Health revisa una base sin crearla ni migrarla: que SQLite la pueda leer,
// que no esté dañada y que no sea de una versión más nueva de sq.
func Health(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&result); err != nil {
		return fmt.Errorf("no es una base de sq o está dañada: %w", err)
	}
	if result != "ok" {
		return fmt.Errorf("la base está dañada: %s", result)
	}
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > len(migrations) {
		return fmt.Errorf("%w (esquema %d; este sq conoce hasta el %d)", ErrNewerSchema, version, len(migrations))
	}
	return nil
}

// ErrNewerSchema indica que la base la escribió una versión más nueva de sq.
var ErrNewerSchema = errors.New("la base es de una versión más nueva de sq")

// migrate aplica las migraciones pendientes, una por transacción. La versión
// se lee dentro de la transacción, que ya tiene el bloqueo de escritura: si
// varios procesos abren a la vez una base vieja, solo uno aplica cada
// migración y los demás la encuentran hecha.
func (s *Store) migrate(ctx context.Context) error {
	// Antes de cambiar el esquema de una base con historia se deja una
	// copia: si la versión nueva trae un problema, se vuelve al binario
	// anterior con su base tal como estaba. Va fuera de la transacción
	// porque VACUUM INTO no corre dentro de una.
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > 0 && version < len(migrations) && s.path != "" {
		dest := fmt.Sprintf("%s.antes-de-v%d", s.path, len(migrations))
		if _, err := os.Lstat(dest); errors.Is(err, os.ErrNotExist) {
			if err := s.Backup(ctx, dest); err != nil && !isBusy(err) {
				// Otro proceso pudo crearla en el mismo instante: basta una.
				if _, serr := os.Lstat(dest); serr != nil {
					return fmt.Errorf("respaldo antes de migrar: %w", err)
				}
			}
		}
	}
	for {
		done, err := s.migrateOne(ctx)
		if err != nil || done {
			return err
		}
	}
}

func (s *Store) migrateOne(ctx context.Context) (done bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback() // no hace nada si ya hubo Commit
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return false, err
	}
	switch {
	case version > len(migrations):
		// Un binario viejo escribiría sin las columnas y reglas nuevas.
		return false, fmt.Errorf("%w (esquema %d; este sq conoce hasta el %d): actualiza con sq update", ErrNewerSchema, version, len(migrations))
	case version == len(migrations):
		return true, nil
	}
	if _, err := tx.ExecContext(ctx, migrations[version]); err != nil {
		return false, fmt.Errorf("versión %d: %w", version+1, err)
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", version+1)); err != nil {
		return false, err
	}
	return false, tx.Commit()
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
	// Thread es la marca con la que sq reconoce, en los registros de Claude
	// y Codex, el hilo que orquesta esta tarea, para cobrarle su consumo.
	Thread string `json:"thread,omitempty"`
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
	// Ya está ahí: otro proceso la movió primero (dos revisores que terminan
	// a la vez). No es un error ni un evento nuevo.
	if t.State == to {
		return t, nil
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
	if !(st.CostUSD >= 0) || math.IsInf(st.CostUSD, 0) {
		return 0, fmt.Errorf("costo del paso %v: se espera un número mayor o igual a 0", st.CostUSD)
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
	t.Thread = usage.Mark(t.Ref, t.CreatedAt)
	return t, nil
}
