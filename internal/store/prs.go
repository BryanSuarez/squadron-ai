package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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
	shadows, err := s.Shadows(ctx)
	if err != nil {
		return nil, err
	}
	var out []Task
	for _, t := range tasks {
		// Una revisión en sombra es de un PR ya cerrado: no se sincroniza.
		if t.Kind == task.KindPRReview && !slices.ContainsFunc(shadows, func(sh Shadow) bool { return sh.TaskID == t.ID }) {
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
		`INSERT INTO reviews (task_id, round, head_sha, provider, family, model, verdict, summary, findings, part, parts, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		taskID, v.Round, v.HeadSHA, v.Provider, v.Family, v.Model, v.Verdict, v.Summary, findings, v.Part, v.Parts, v.CreatedAt.UnixMilli())
	return v, err
}

// Verdicts devuelve todos los veredictos de una tarea, en orden.
func (s *Store) Verdicts(ctx context.Context, taskID int64) ([]review.Verdict, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT round, head_sha, provider, family, model, verdict, summary, findings, part, parts, created_at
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
		if err := rows.Scan(&v.Round, &v.HeadSHA, &v.Provider, &v.Family, &v.Model, &v.Verdict, &v.Summary, &findings, &v.Part, &v.Parts, &at); err != nil {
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
	// ActionMergeRequested se guarda antes de llamar a GitHub: si un sync ve
	// el PR mergeado antes de que termine sq pr merge, sabe que fue la squad.
	ActionMergeRequested = "merge_requested"
	ActionMerged         = "merged"
	// ActionApproved: la aprobación de un commit ya está en GitHub. Un
	// reintento de sq pr merge no la repite.
	ActionApproved = "approved"
	// ActionPostRequested se guarda antes de publicar y ActionPostFailed si
	// GitHub rechazó la publicación. Un post_requested sin desenlace significa
	// que no se sabe si la revisión llegó: no se publica otra a ciegas.
	ActionPostRequested = "post_requested"
	ActionPostFailed    = "post_failed"
)

type PRAction struct {
	TaskID    int64     `json:"taskId"`
	Round     int       `json:"round"`
	Action    string    `json:"action"`
	Human     bool      `json:"human"`
	HeadSHA   string    `json:"headSha,omitempty"`
	Detail    string    `json:"detail,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// LastAction devuelve la acción más reciente de una tarea sobre un commit,
// entre las indicadas.
func (s *Store) LastAction(ctx context.Context, taskID int64, headSHA string, actions ...string) (PRAction, bool, error) {
	all, err := s.PRActions(ctx, taskID)
	if err != nil {
		return PRAction{}, false, err
	}
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].HeadSHA == headSHA && slices.Contains(actions, all[i].Action) {
			return all[i], true, nil
		}
	}
	return PRAction{}, false, nil
}

func (s *Store) AddPRAction(ctx context.Context, a PRAction) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO pr_actions (task_id, round, action, human, head_sha, detail, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		a.TaskID, a.Round, a.Action, a.Human, a.HeadSHA, a.Detail, s.now().UnixMilli())
	return err
}

// PRActions devuelve las acciones de una tarea (de todas si taskID es 0),
// en orden.
func (s *Store) PRActions(ctx context.Context, taskID int64) ([]PRAction, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT task_id, round, action, human, head_sha, detail, created_at FROM pr_actions
		 WHERE ? = 0 OR task_id = ? ORDER BY id`, taskID, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PRAction
	for rows.Next() {
		var a PRAction
		var at int64
		if err := rows.Scan(&a.TaskID, &a.Round, &a.Action, &a.Human, &a.HeadSHA, &a.Detail, &at); err != nil {
			return nil, err
		}
		a.CreatedAt = time.UnixMilli(at)
		out = append(out, a)
	}
	return out, rows.Err()
}

// SpokeOn indica si la squad ya le habló al autor (cambios pedidos o un
// comentario aprobado) sobre ese commit: hasta que suba otro, le toca a él.
func (s *Store) SpokeOn(ctx context.Context, taskID int64, headSHA string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT count(*) FROM pr_actions WHERE task_id = ? AND head_sha = ? AND action IN (?, ?)`,
		taskID, headSHA, ActionPosted, ActionCommented).Scan(&n)
	return n > 0, err
}

// HasAction indica si la tarea tiene una acción de ese tipo.
func (s *Store) HasAction(ctx context.Context, taskID int64, action string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT count(*) FROM pr_actions WHERE task_id = ? AND action = ?`, taskID, action).Scan(&n)
	return n > 0, err
}

// GateDecision es la decisión vigente de una compuerta, con la propuesta
// que el humano vio al decidir.
type GateDecision struct {
	Status     string    // "" si nunca se propuso, pending, approved o rejected
	Proposal   string    // texto de la propuesta pendiente o de la decidida
	ProposalID int64     // id de esa propuesta
	At         time.Time // momento de la última entrada
}

// LatestGate devuelve la decisión vigente de una compuerta. Si ya se
// decidió, Proposal es exactamente la propuesta sobre la que se decidió.
func (s *Store) LatestGate(ctx context.Context, taskID int64, g gate.Gate) (GateDecision, error) {
	entries, err := s.Gates(ctx, taskID)
	if err != nil {
		return GateDecision{}, err
	}
	byID := map[int64]GateEntry{}
	var d GateDecision
	for _, e := range entries {
		if e.Gate != g {
			continue
		}
		byID[e.ID] = e
		d.Status, d.At = e.Status, e.CreatedAt
		switch {
		case e.Status == "pending":
			d.Proposal, d.ProposalID = e.Proposal, e.ID
		case e.ProposalID != 0:
			d.Proposal, d.ProposalID = byID[e.ProposalID].Proposal, e.ProposalID
		}
	}
	return d, nil
}

// Assignment es un encargo de revisión: quién revisa y qué commit.
type Assignment struct {
	ID       int64  `json:"id"`
	TaskID   int64  `json:"taskId"`
	Provider string `json:"provider"`
	// Family es el driver de T3 del revisor: la revisión cruzada compara
	// familias. Vacío en encargos de antes de la versión 5 del esquema.
	Family    string    `json:"family,omitempty"`
	Model     string    `json:"model"`
	HeadSHA   string    `json:"headSha"`
	Used      bool      `json:"used"`
	CreatedAt time.Time `json:"createdAt"`
	// Part y Parts: qué parte del PR cubre el encargo. Cero = el PR entero.
	Part  int `json:"part,omitempty"`
	Parts int `json:"parts,omitempty"`
}

// AddAssignment registra un encargo de revisión al delegarlo.
func (s *Store) AddAssignment(ctx context.Context, a Assignment) (Assignment, error) {
	a.CreatedAt = time.UnixMilli(s.now().UnixMilli())
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO review_assignments (task_id, provider, family, model, head_sha, part, parts, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		a.TaskID, a.Provider, a.Family, a.Model, a.HeadSHA, a.Part, a.Parts, a.CreatedAt.UnixMilli())
	if err != nil {
		return a, err
	}
	a.ID, err = res.LastInsertId()
	return a, err
}

// Assignment devuelve un encargo de revisión.
func (s *Store) Assignment(ctx context.Context, id int64) (Assignment, error) {
	var a Assignment
	var used, at int64
	err := s.db.QueryRowContext(ctx,
		`SELECT id, task_id, provider, family, model, head_sha, part, parts, used_at, created_at FROM review_assignments WHERE id = ?`, id).
		Scan(&a.ID, &a.TaskID, &a.Provider, &a.Family, &a.Model, &a.HeadSHA, &a.Part, &a.Parts, &used, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return a, fmt.Errorf("encargo de revisión %d: %w", id, ErrNotFound)
	}
	a.Used, a.CreatedAt = used != 0, time.UnixMilli(at)
	return a, err
}

// UseAssignment marca el encargo como respondido. Solo una vez: un encargo
// no puede aportar dos veredictos.
// RecordVerdict marca el encargo como usado y guarda su veredicto en una sola
// transacción: si el proceso muere en medio, el encargo no queda gastado sin
// veredicto (habría que pagar otra revisión).
func (s *Store) RecordVerdict(ctx context.Context, assignmentID int64, v review.Verdict) (review.Verdict, error) {
	findings, err := json.Marshal(v.Findings)
	if err != nil {
		return v, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return v, err
	}
	defer tx.Rollback() // no hace nada si ya hubo Commit
	now := s.now().UnixMilli()
	var taskID int64
	err = tx.QueryRowContext(ctx,
		`UPDATE review_assignments SET used_at = ? WHERE id = ? AND used_at = 0 RETURNING task_id`, now, assignmentID).Scan(&taskID)
	if errors.Is(err, sql.ErrNoRows) {
		return v, fmt.Errorf("el encargo de revisión %d ya tiene veredicto: delega uno nuevo", assignmentID)
	}
	if err != nil {
		return v, err
	}
	v.CreatedAt = time.UnixMilli(now)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO reviews (task_id, round, head_sha, provider, family, model, verdict, summary, findings, part, parts, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		taskID, v.Round, v.HeadSHA, v.Provider, v.Family, v.Model, v.Verdict, v.Summary, findings, v.Part, v.Parts, now); err != nil {
		return v, err
	}
	return v, tx.Commit()
}

func (s *Store) UseAssignment(ctx context.Context, id int64) (Assignment, error) {
	a, err := s.Assignment(ctx, id)
	if err != nil {
		return a, err
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE review_assignments SET used_at = ? WHERE id = ? AND used_at = 0`, s.now().UnixMilli(), id)
	if err != nil {
		return a, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return a, fmt.Errorf("el encargo de revisión %d ya tiene veredicto: delega uno nuevo", id)
	}
	a.Used = true
	return a, nil
}

// PRTasksSince devuelve las revisiones de PR creadas desde since.
func (s *Store) PRTasksSince(ctx context.Context, since time.Time) ([]Task, error) {
	// Sin las revisiones en sombra: no son trabajo que la squad le quitó al
	// humano y falsearían las métricas.
	rows, err := s.db.QueryContext(ctx, taskSelect+` WHERE kind = ? AND created_at >= ?
		AND id NOT IN (SELECT task_id FROM shadow_reviews) ORDER BY id`,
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

// SavePlan guarda el reparto de un commit en partes. Si ya había uno para ese
// commit lo reemplaza: quien llama decide si todavía se puede.
func (s *Store) SavePlan(ctx context.Context, taskID int64, headSHA string, parts []review.Part) error {
	data, err := json.Marshal(parts)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO review_plans (task_id, head_sha, parts, created_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT (task_id, head_sha) DO UPDATE SET parts = excluded.parts, created_at = excluded.created_at`,
		taskID, headSHA, data, s.now().UnixMilli())
	return err
}

// Plan devuelve el reparto guardado para un commit; nil si se revisa entero.
func (s *Store) Plan(ctx context.Context, taskID int64, headSHA string) ([]review.Part, error) {
	var data string
	err := s.db.QueryRowContext(ctx,
		`SELECT parts FROM review_plans WHERE task_id = ? AND head_sha = ?`, taskID, headSHA).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var parts []review.Part
	if err := json.Unmarshal([]byte(data), &parts); err != nil {
		return nil, fmt.Errorf("reparto de la tarea %d: %w", taskID, err)
	}
	return parts, nil
}

// AssignmentsOn cuenta los encargos de revisión hechos sobre un commit.
func (s *Store) AssignmentsOn(ctx context.Context, taskID int64, headSHA string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT count(*) FROM review_assignments WHERE task_id = ? AND head_sha = ?`, taskID, headSHA).Scan(&n)
	return n, err
}
