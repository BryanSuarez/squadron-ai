package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/BryanSuarez/squadron-ai/internal/result"
)

// ProgressEntry es un paso que la squad empezó en una tarea.
type ProgressEntry struct {
	Step string `json:"step"`
	Note string `json:"note,omitempty"`
	// Actor es quien tomó la tarea, solo en el primer paso.
	Actor string    `json:"actor,omitempty"`
	At    time.Time `json:"at"`
}

func (s *Store) AddProgress(ctx context.Context, taskID int64, e ProgressEntry) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO progress (task_id, step, note, actor, created_at) VALUES (?, ?, ?, ?, ?)`,
		taskID, e.Step, e.Note, e.Actor, s.now().UnixMilli())
	return err
}

// Progress devuelve los pasos de una tarea, en orden.
func (s *Store) Progress(ctx context.Context, taskID int64) ([]ProgressEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT step, note, actor, created_at FROM progress WHERE task_id = ? ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProgressEntry{}
	for rows.Next() {
		var e ProgressEntry
		var at int64
		if err := rows.Scan(&e.Step, &e.Note, &e.Actor, &at); err != nil {
			return nil, err
		}
		e.At = time.UnixMilli(at)
		out = append(out, e)
	}
	return out, rows.Err()
}

// CrossReview es el veredicto de otro proveedor sobre el trabajo de la squad.
type CrossReview struct {
	PR       string             `json:"pr,omitempty"`
	SHA      string             `json:"sha,omitempty"`
	Reviewer string             `json:"reviewer"`
	Verdict  string             `json:"verdict"`
	Summary  string             `json:"summary"`
	Findings []result.Finding   `json:"findings"`
	Criteria []result.Criterion `json:"criteria,omitempty"`
	At       time.Time          `json:"at"`
}

func (s *Store) AddCrossReview(ctx context.Context, taskID int64, r CrossReview) error {
	findings, err := json.Marshal(append([]result.Finding{}, r.Findings...))
	if err != nil {
		return err
	}
	criteria, err := json.Marshal(append([]result.Criterion{}, r.Criteria...))
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO cross_reviews (task_id, pr, sha, reviewer, verdict, summary, findings, criteria, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		taskID, r.PR, r.SHA, r.Reviewer, r.Verdict, r.Summary, string(findings), string(criteria), s.now().UnixMilli())
	return err
}

// CrossReviews devuelve los veredictos de una tarea sobre su lista de criterios
// vigente, del más viejo al más nuevo.
func (s *Store) CrossReviews(ctx context.Context, taskID int64) ([]CrossReview, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT pr, sha, reviewer, verdict, summary, findings, criteria, created_at FROM cross_reviews
		 WHERE task_id = ? AND id > coalesce((SELECT max(after_review) FROM criteria WHERE task_id = ?), 0) ORDER BY id`, taskID, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CrossReview{}
	for rows.Next() {
		var r CrossReview
		var findings, criteria string
		var at int64
		if err := rows.Scan(&r.PR, &r.SHA, &r.Reviewer, &r.Verdict, &r.Summary, &findings, &criteria, &at); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(findings), &r.Findings), json.Unmarshal([]byte(criteria), &r.Criteria)); err != nil {
			return nil, err
		}
		r.At = time.UnixMilli(at)
		out = append(out, r)
	}
	return out, rows.Err()
}

// Criterion es un criterio de aceptación de una tarea.
type Criterion struct {
	N    int    `json:"n"`
	Text string `json:"text"`
}

// SetCriteria reemplaza la lista de criterios de una tarea. Si cambió, las
// revisiones hechas hasta ahora dejan de contar; repetir la misma no cambia nada.
func (s *Store) SetCriteria(ctx context.Context, taskID int64, texts []string) error {
	now, err := s.Criteria(ctx, taskID)
	if err != nil {
		return err
	}
	if slices.EqualFunc(now, texts, func(c Criterion, text string) bool { return c.Text == text }) {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var last int64
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(id), 0) FROM cross_reviews WHERE task_id = ?`, taskID).Scan(&last); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM criteria WHERE task_id = ?`, taskID); err != nil {
		return err
	}
	for i, text := range texts {
		if _, err := tx.ExecContext(ctx, `INSERT INTO criteria (task_id, n, text, after_review) VALUES (?, ?, ?, ?)`, taskID, i+1, text, last); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Criteria(ctx context.Context, taskID int64) ([]Criterion, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT n, text FROM criteria WHERE task_id = ? ORDER BY n`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Criterion{}
	for rows.Next() {
		var c Criterion
		if err := rows.Scan(&c.N, &c.Text); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
