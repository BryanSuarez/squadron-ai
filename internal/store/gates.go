package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/BryanSuarez/squadron-ai/internal/gate"
	"github.com/BryanSuarez/squadron-ai/internal/task"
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
	ID       int64     `json:"id"`
	Gate     gate.Gate `json:"gate"`
	Status   string    `json:"status"`
	Proposal string    `json:"proposal,omitempty"`
	Quote    string    `json:"quote,omitempty"`
	// ProposalID: en una decisión, la propuesta que el humano vio.
	ProposalID int64     `json:"proposalId,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
}

// ProposeGate deja una compuerta pendiente con lo que se propone al humano y
// devuelve el id de la propuesta.
func (s *Store) ProposeGate(ctx context.Context, id int64, g gate.Gate, proposal string) (int64, error) {
	if strings.TrimSpace(proposal) == "" {
		return 0, errors.New("la propuesta está vacía: el humano necesita ver qué aprueba")
	}
	if _, err := s.Task(ctx, id); err != nil {
		return 0, err
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO gates (task_id, gate, status, proposal, created_at) VALUES (?, ?, 'pending', ?, ?)`,
		id, g, proposal, s.now().UnixMilli())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ErrStaleProposal indica que la propuesta que vio el humano ya no es la
// vigente: hubo otra después.
var ErrStaleProposal = errors.New("la propuesta cambió desde que el humano la vio")

// DecideGate registra la decisión del humano con sus propias palabras y la
// ata a la propuesta pendiente. Solo se decide lo que está pendiente: no se
// aprueba algo que nunca se propuso. Si expected no es 0, la propuesta
// pendiente tiene que ser esa: así una decisión no autoriza otro texto.
func (s *Store) DecideGate(ctx context.Context, id int64, g gate.Gate, approved bool, quote string, expected int64) error {
	if strings.TrimSpace(quote) == "" {
		return errors.New("falta la cita del humano: registra sus palabras exactas al decidir")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var lastID int64
	var status string
	err = tx.QueryRowContext(ctx,
		`SELECT id, status FROM gates WHERE task_id = ? AND gate = ? ORDER BY id DESC LIMIT 1`, id, g).Scan(&lastID, &status)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && status != "pending") {
		return fmt.Errorf("la compuerta %q no está pendiente (estado: %q): propónla primero", g, status)
	}
	if err != nil {
		return err
	}
	if expected != 0 && expected != lastID {
		return fmt.Errorf("compuerta %q: el humano decidió sobre la propuesta %d y la vigente es la %d: %w", g, expected, lastID, ErrStaleProposal)
	}
	decision := "rejected"
	if approved {
		decision = "approved"
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO gates (task_id, gate, status, quote, proposal_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, g, decision, quote, lastID, s.now().UnixMilli()); err != nil {
		return err
	}
	return tx.Commit()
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
		`SELECT id, gate, status, proposal, quote, proposal_id, created_at FROM gates WHERE task_id = ? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GateEntry
	for rows.Next() {
		var e GateEntry
		var at int64
		if err := rows.Scan(&e.ID, &e.Gate, &e.Status, &e.Proposal, &e.Quote, &e.ProposalID, &at); err != nil {
			return nil, err
		}
		e.CreatedAt = time.UnixMilli(at)
		out = append(out, e)
	}
	return out, rows.Err()
}

// Approvals cuenta cuántas veces el humano aprobó una compuerta de la tarea.
func (s *Store) Approvals(ctx context.Context, id int64, g gate.Gate) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT count(*) FROM gates WHERE task_id = ? AND gate = ? AND status = 'approved'`, id, g).Scan(&n)
	return n, err
}

// Decision es una aprobación o un rechazo del humano.
type Decision struct {
	TaskType string
	Approved bool
}

// Decisions devuelve las decisiones humanas sobre el trabajo de la squad, de
// la más antigua a la más reciente, con el tipo de su tarea. Las de
// presupuesto no cuentan: hablan de cuánto gastar, no de la calidad.
func (s *Store) Decisions(ctx context.Context) ([]Decision, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT t.type, g.status FROM gates g JOIN tasks t ON t.id = g.task_id
		 WHERE g.status IN ('approved', 'rejected') AND g.gate != ? ORDER BY g.id`, gate.Budget)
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

// PendingGate es una propuesta que espera la respuesta del humano.
type PendingGate struct {
	Task       int64     `json:"task"`
	Ref        string    `json:"ref"`
	Title      string    `json:"title"`
	Kind       string    `json:"kind"`
	State      string    `json:"state"`
	Gate       gate.Gate `json:"gate"`
	ProposalID int64     `json:"proposalId"`
	Proposal   string    `json:"proposal"`
	Since      time.Time `json:"since"`
}

// PendingGates devuelve las propuestas sin responder de las tareas que
// siguen abiertas, de la más vieja a la más nueva. Una propuesta cuenta solo
// si es lo último que pasó con esa compuerta en su tarea.
func (s *Store) PendingGates(ctx context.Context) ([]PendingGate, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT t.id, t.ref, t.title, t.kind, t.state, g.gate, g.id, g.proposal, g.created_at
		 FROM gates g JOIN tasks t ON t.id = g.task_id
		 WHERE g.status = 'pending'
		   AND g.id = (SELECT max(id) FROM gates WHERE task_id = g.task_id AND gate = g.gate)
		   AND t.state NOT IN (?, ?, ?)
		 ORDER BY g.created_at, g.id`, task.Done, task.Failed, task.Closed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PendingGate{}
	for rows.Next() {
		var p PendingGate
		var at int64
		if err := rows.Scan(&p.Task, &p.Ref, &p.Title, &p.Kind, &p.State, &p.Gate, &p.ProposalID, &p.Proposal, &at); err != nil {
			return nil, err
		}
		p.Since = time.UnixMilli(at)
		out = append(out, p)
	}
	return out, rows.Err()
}
