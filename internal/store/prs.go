package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/BryanSuarez/squadron-ai/internal/gate"
	"github.com/BryanSuarez/squadron-ai/internal/github"
	"github.com/BryanSuarez/squadron-ai/internal/result"
	"github.com/BryanSuarez/squadron-ai/internal/review"
	"github.com/BryanSuarez/squadron-ai/internal/task"
)

// StoredPR es la última foto de un PR y la tarea de Linear que se le encontró.
type StoredPR struct {
	PR       github.PR `json:"pr"`
	Linked   string    `json:"linkedIssue,omitempty"`
	SyncedAt time.Time `json:"syncedAt"`
}

// SavePR guarda (o reemplaza) la foto del PR de una tarea.
func (s *Store) SavePR(ctx context.Context, taskID int64, pr github.PR, linked string) error {
	snap, err := json.Marshal(pr)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO pull_requests (task_id, repo, number, head_sha, state, linked_issue, snapshot, synced_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (task_id) DO UPDATE SET head_sha = excluded.head_sha, state = excluded.state,
		   linked_issue = excluded.linked_issue, snapshot = excluded.snapshot, synced_at = excluded.synced_at`,
		taskID, pr.Repo, pr.Number, pr.HeadSHA, pr.State, linked, snap, s.now().UnixMilli())
	return err
}

// PullRequest devuelve la foto guardada del PR de una tarea.
func (s *Store) PullRequest(ctx context.Context, taskID int64) (StoredPR, error) {
	var snap string
	var out StoredPR
	var at int64
	err := s.db.QueryRowContext(ctx,
		`SELECT snapshot, linked_issue, synced_at FROM pull_requests WHERE task_id = ?`, taskID).Scan(&snap, &out.Linked, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return StoredPR{}, fmt.Errorf("la tarea %d no tiene PR sincronizado (corre sq pr sync): %w", taskID, ErrNotFound)
	}
	if err != nil {
		return StoredPR{}, err
	}
	if err := json.Unmarshal([]byte(snap), &out.PR); err != nil {
		return StoredPR{}, fmt.Errorf("foto del PR de la tarea %d: %w", taskID, err)
	}
	out.SyncedAt = time.UnixMilli(at)
	return out, nil
}

// OpenPRTasks devuelve las revisiones de PR que siguen activas. Se vuelven a
// sincronizar aunque GitHub ya no las liste: al publicar una revisión,
// GitHub saca al humano de los revisores pedidos.
func (s *Store) OpenPRTasks(ctx context.Context) ([]Task, error) {
	tasks, err := s.ListTasks(ctx, false)
	if err != nil {
		return nil, err
	}
	var out []Task
	for _, t := range tasks {
		if t.Kind == task.KindPRReview {
			out = append(out, t)
		}
	}
	return out, nil
}

// AddVerdict guarda el veredicto de un revisor.
func (s *Store) AddVerdict(ctx context.Context, taskID int64, v review.Verdict) (review.Verdict, error) {
	findings, err := json.Marshal(v.Findings)
	if err != nil {
		return v, err
	}
	v.CreatedAt = time.UnixMilli(s.now().UnixMilli())
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO reviews (task_id, round, head_sha, provider, model, verdict, summary, findings, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		taskID, v.Round, v.HeadSHA, v.Provider, v.Model, v.Verdict, v.Summary, findings, v.CreatedAt.UnixMilli())
	return v, err
}

// Verdicts devuelve todos los veredictos de una tarea, en orden.
func (s *Store) Verdicts(ctx context.Context, taskID int64) ([]review.Verdict, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT round, head_sha, provider, model, verdict, summary, findings, created_at
		 FROM reviews WHERE task_id = ? ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []review.Verdict
	for rows.Next() {
		var v review.Verdict
		var findings string
		var at int64
		if err := rows.Scan(&v.Round, &v.HeadSHA, &v.Provider, &v.Model, &v.Verdict, &v.Summary, &findings, &at); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(findings), &v.Findings); err != nil {
			return nil, err
		}
		if v.Findings == nil {
			v.Findings = []result.Finding{}
		}
		v.CreatedAt = time.UnixMilli(at)
		out = append(out, v)
	}
	return out, rows.Err()
}

// Acciones de la squad en GitHub.
const (
	ActionPosted    = "posted"    // revisión con cambios pedidos
	ActionCommented = "commented" // comentario libre aprobado por el humano
	ActionMerged    = "merged"
)

type PRAction struct {
	TaskID    int64     `json:"taskId"`
	Round     int       `json:"round"`
	Action    string    `json:"action"`
	Human     bool      `json:"human"`
	Detail    string    `json:"detail,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

func (s *Store) AddPRAction(ctx context.Context, a PRAction) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO pr_actions (task_id, round, action, human, detail, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		a.TaskID, a.Round, a.Action, a.Human, a.Detail, s.now().UnixMilli())
	return err
}

// PRActions devuelve las acciones de una tarea (de todas si taskID es 0),
// en orden.
func (s *Store) PRActions(ctx context.Context, taskID int64) ([]PRAction, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT task_id, round, action, human, detail, created_at FROM pr_actions
		 WHERE ? = 0 OR task_id = ? ORDER BY id`, taskID, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PRAction
	for rows.Next() {
		var a PRAction
		var at int64
		if err := rows.Scan(&a.TaskID, &a.Round, &a.Action, &a.Human, &a.Detail, &at); err != nil {
			return nil, err
		}
		a.CreatedAt = time.UnixMilli(at)
		out = append(out, a)
	}
	return out, rows.Err()
}

// PostedRound es la última ronda en la que la squad ya le habló al autor
// (cambios pedidos o un comentario aprobado por el humano): hasta que suba
// commits nuevos, le toca a él.
func (s *Store) PostedRound(ctx context.Context, taskID int64) (int, error) {
	var round int
	err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(round), 0) FROM pr_actions WHERE task_id = ? AND action IN (?, ?)`,
		taskID, ActionPosted, ActionCommented).Scan(&round)
	return round, err
}

// GateDecision es la decisión vigente de una compuerta, con la propuesta
// que el humano vio al decidir.
type GateDecision struct {
	Status   string    // "" si nunca se propuso, pending, approved o rejected
	Proposal string    // propuesta pendiente más reciente antes de la decisión
	At       time.Time // momento de la última entrada
}

// LatestGate devuelve la decisión vigente de una compuerta.
func (s *Store) LatestGate(ctx context.Context, taskID int64, g gate.Gate) (GateDecision, error) {
	entries, err := s.Gates(ctx, taskID)
	if err != nil {
		return GateDecision{}, err
	}
	var d GateDecision
	for _, e := range entries {
		if e.Gate != g {
			continue
		}
		d.Status, d.At = e.Status, e.CreatedAt
		if e.Status == "pending" {
			d.Proposal = e.Proposal
		}
	}
	return d, nil
}

// PRTasksSince devuelve las revisiones de PR creadas desde since.
func (s *Store) PRTasksSince(ctx context.Context, since time.Time) ([]Task, error) {
	rows, err := s.db.QueryContext(ctx, taskSelect+` WHERE kind = ? AND created_at >= ? ORDER BY id`,
		task.KindPRReview, since.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
