package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/BryanSuarez/squadron-ai/internal/gate"
)

// ClassifyTask fija el tipo de entregable. Si cambia y el entendimiento ya
// estaba aprobado, la aprobación deja de valer: lo que se aprobó era otra cosa.
func (s *Store) ClassifyTask(ctx context.Context, id int64, typ, note string) (Task, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback()

	t, err := s.taskBy(ctx, tx, "id = ?", id)
	if err != nil {
		return Task{}, err
	}
	now := s.now().UnixMilli()
	if _, err := tx.ExecContext(ctx, `UPDATE tasks SET type = ?, updated_at = ? WHERE id = ?`, typ, now, id); err != nil {
		return Task{}, err
	}
	if t.Type != "" && t.Type != typ {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO gates (task_id, gate, status, proposal, created_at) VALUES (?, ?, 'pending', ?, ?)`,
			id, gate.Understanding, "reclasificada de "+t.Type+" a "+typ+": "+note, now); err != nil {
			return Task{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Task{}, err
	}
	t.Type = typ
	return t, nil
}

// GateEntry es una decisión (o propuesta) sobre una compuerta.
type GateEntry struct {
	Gate      gate.Gate `json:"gate"`
	Status    string    `json:"status"`
	Proposal  string    `json:"proposal,omitempty"`
	Quote     string    `json:"quote,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// ProposeGate deja una compuerta pendiente con lo que se propone al humano.
func (s *Store) ProposeGate(ctx context.Context, id int64, g gate.Gate, proposal string) error {
	if strings.TrimSpace(proposal) == "" {
		return errors.New("la propuesta está vacía: el humano necesita ver qué aprueba")
	}
	if _, err := s.Task(ctx, id); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO gates (task_id, gate, status, proposal, created_at) VALUES (?, ?, 'pending', ?, ?)`,
		id, g, proposal, s.now().UnixMilli())
	return err
}

// DecideGate registra la decisión del humano con sus propias palabras. Solo
// se decide lo que está pendiente: no se aprueba algo que nunca se propuso.
func (s *Store) DecideGate(ctx context.Context, id int64, g gate.Gate, approved bool, quote string) error {
	if strings.TrimSpace(quote) == "" {
		return errors.New("falta la cita del humano: registra sus palabras exactas al decidir")
	}
	st, err := s.GateStatus(ctx, id)
	if err != nil {
		return err
	}
	if st[g] != "pending" {
		return fmt.Errorf("la compuerta %q no está pendiente (estado: %q): propónla primero", g, st[g])
	}
	status := "rejected"
	if approved {
		status = "approved"
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO gates (task_id, gate, status, quote, created_at) VALUES (?, ?, ?, ?, ?)`,
		id, g, status, quote, s.now().UnixMilli())
	return err
}

// GateStatus devuelve el estado vigente de cada compuerta de la tarea.
func (s *Store) GateStatus(ctx context.Context, id int64) (gate.Status, error) {
	entries, err := s.Gates(ctx, id)
	if err != nil {
		return nil, err
	}
	st := gate.Status{}
	for _, e := range entries { // en orden: la última gana
		st[e.Gate] = e.Status
	}
	return st, nil
}

// Gates devuelve el historial de compuertas de la tarea, en orden.
func (s *Store) Gates(ctx context.Context, id int64) ([]GateEntry, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT gate, status, proposal, quote, created_at FROM gates WHERE task_id = ? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GateEntry
	for rows.Next() {
		var e GateEntry
		var at int64
		if err := rows.Scan(&e.Gate, &e.Status, &e.Proposal, &e.Quote, &at); err != nil {
			return nil, err
		}
		e.CreatedAt = time.UnixMilli(at)
		out = append(out, e)
	}
	return out, rows.Err()
}

// Decision es una aprobación o un rechazo del humano.
type Decision struct {
	TaskType string
	Approved bool
}

// Decisions devuelve todas las decisiones humanas, de la más antigua a la
// más reciente, con el tipo de su tarea.
func (s *Store) Decisions(ctx context.Context) ([]Decision, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT t.type, g.status FROM gates g JOIN tasks t ON t.id = g.task_id
		 WHERE g.status IN ('approved', 'rejected') ORDER BY g.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Decision
	for rows.Next() {
		var d Decision
		var status string
		if err := rows.Scan(&d.TaskType, &status); err != nil {
			return nil, err
		}
		d.Approved = status == "approved"
		out = append(out, d)
	}
	return out, rows.Err()
}
