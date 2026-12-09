package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Shadow es una revisión en sombra: la squad revisa un PR que el humano ya
// revisó, sin publicar nada, para comparar su veredicto con el de él.
type Shadow struct {
	TaskID     int64     `json:"task"`
	Human      string    `json:"human"`    // approve | request_changes
	HumanSHA   string    `json:"humanSha"` // commit que revisó el humano
	ReviewedAt time.Time `json:"reviewedAt"`
}

// SaveShadow marca la tarea como revisión en sombra con el veredicto del
// humano. Repetirlo actualiza el veredicto (el humano pudo revisar de nuevo).
func (s *Store) SaveShadow(ctx context.Context, sh Shadow) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO shadow_reviews (task_id, human, human_sha, reviewed_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT (task_id) DO UPDATE SET human = excluded.human, human_sha = excluded.human_sha, reviewed_at = excluded.reviewed_at`,
		sh.TaskID, sh.Human, sh.HumanSHA, sh.ReviewedAt.UnixMilli())
	return err
}

// Shadow devuelve la revisión en sombra de una tarea, si lo es.
func (s *Store) Shadow(ctx context.Context, taskID int64) (Shadow, bool, error) {
	sh := Shadow{TaskID: taskID}
	var at int64
	err := s.db.QueryRowContext(ctx,
		`SELECT human, human_sha, reviewed_at FROM shadow_reviews WHERE task_id = ?`, taskID).Scan(&sh.Human, &sh.HumanSHA, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return Shadow{}, false, nil
	}
	sh.ReviewedAt = time.UnixMilli(at)
	return sh, err == nil, err
}

// Shadows devuelve todas las revisiones en sombra, de la más vieja a la más nueva.
func (s *Store) Shadows(ctx context.Context) ([]Shadow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT task_id, human, human_sha, reviewed_at FROM shadow_reviews ORDER BY task_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Shadow
	for rows.Next() {
		var sh Shadow
		var at int64
		if err := rows.Scan(&sh.TaskID, &sh.Human, &sh.HumanSHA, &at); err != nil {
			return nil, err
		}
		sh.ReviewedAt = time.UnixMilli(at)
		out = append(out, sh)
	}
	return out, rows.Err()
}
