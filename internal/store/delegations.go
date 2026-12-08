package store

import (
	"context"
	"slices"
	"strings"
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

// Families devuelve, ordenadas y sin repetir, las familias de proveedor que
// recibieron encargos de esos roles en la tarea.
func (s *Store) Families(ctx context.Context, taskID int64, roles []string) ([]string, error) {
	if len(roles) == 0 {
		return nil, nil
	}
	args := []any{taskID}
	for _, r := range roles {
		args = append(args, r)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT family FROM delegations WHERE task_id = ? AND role IN (?`+strings.Repeat(", ?", len(roles)-1)+`)`, args...)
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

// PendingFamilies devuelve las familias con encargos de revisión sin
// veredicto sobre ese commit del PR.
func (s *Store) PendingFamilies(ctx context.Context, taskID int64, headSHA string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT CASE family WHEN '' THEN provider ELSE family END FROM review_assignments
		 WHERE task_id = ? AND head_sha = ? AND used_at = 0`, taskID, headSHA)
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
