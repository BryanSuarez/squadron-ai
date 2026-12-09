package store

import (
	"context"
	"slices"
	"time"
)

// Delegation es un encargo de la squad en una tarea.
type Delegation struct {
	ID        int64     `json:"id"`
	TaskID    int64     `json:"taskId"`
	Role      string    `json:"role"`
	Provider  string    `json:"provider"`
	Family    string    `json:"family"`
	Model     string    `json:"model"`
	CreatedAt time.Time `json:"createdAt"`
}

// AddDelegation registra un encargo al delegarlo.
func (s *Store) AddDelegation(ctx context.Context, d Delegation) (Delegation, error) {
	d.CreatedAt = time.UnixMilli(s.now().UnixMilli())
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO delegations (task_id, role, provider, family, model, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		d.TaskID, d.Role, d.Provider, d.Family, d.Model, d.CreatedAt.UnixMilli())
	if err != nil {
		return d, err
	}
	d.ID, err = res.LastInsertId()
	return d, err
}

// Delegations devuelve los encargos de la tarea, en orden.
func (s *Store) Delegations(ctx context.Context, taskID int64) ([]Delegation, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, task_id, role, provider, family, model, created_at FROM delegations WHERE task_id = ? ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Delegation
	for rows.Next() {
		var d Delegation
		var at int64
		if err := rows.Scan(&d.ID, &d.TaskID, &d.Role, &d.Provider, &d.Family, &d.Model, &at); err != nil {
			return nil, err
		}
		d.CreatedAt = time.UnixMilli(at)
		out = append(out, d)
	}
	return out, rows.Err()
}

// PendingFamilies devuelve las familias con encargos de revisión sin
// veredicto sobre ese commit del PR.
func (s *Store) PendingFamilies(ctx context.Context, taskID int64, headSHA string, part int) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT CASE family WHEN '' THEN provider ELSE family END FROM review_assignments
		 WHERE task_id = ? AND head_sha = ? AND part = ? AND used_at = 0`, taskID, headSHA, part)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	slices.Sort(out)
	return out, rows.Err()
}
