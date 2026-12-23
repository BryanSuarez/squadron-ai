package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/BryanSuarez/squadron-ai/internal/result"
)

// ProgressEntry es un paso que la squad empezó en una tarea.
type ProgressEntry struct {
	Step string    `json:"step"`
	Note string    `json:"note,omitempty"`
	At   time.Time `json:"at"`
}

func (s *Store) AddProgress(ctx context.Context, taskID int64, step, note string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO progress (task_id, step, note, created_at) VALUES (?, ?, ?, ?)`,
		taskID, step, note, s.now().UnixMilli())
	return err
}

// Progress devuelve los pasos de una tarea, en orden.
func (s *Store) Progress(ctx context.Context, taskID int64) ([]ProgressEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT step, note, created_at FROM progress WHERE task_id = ? ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProgressEntry{}
	for rows.Next() {
		var e ProgressEntry
		var at int64
		if err := rows.Scan(&e.Step, &e.Note, &at); err != nil {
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

// CrossReviews devuelve los veredictos de una tarea, del más viejo al más nuevo.
func (s *Store) CrossReviews(ctx context.Context, taskID int64) ([]CrossReview, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT pr, sha, reviewer, verdict, summary, findings, criteria, created_at FROM cross_reviews WHERE task_id = ? ORDER BY id`, taskID)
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

// SetCriteria reemplaza la lista de criterios de una tarea.
func (s *Store) SetCriteria(ctx context.Context, taskID int64, texts []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM criteria WHERE task_id = ?`, taskID); err != nil {
		return err
	}
	for i, text := range texts {
		if _, err := tx.ExecContext(ctx, `INSERT INTO criteria (task_id, n, text) VALUES (?, ?, ?)`, taskID, i+1, text); err != nil {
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
