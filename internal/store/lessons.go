package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Lesson es una corrección del humano que la squad debe recordar.
type Lesson struct {
	ID        int64     `json:"id"`
	Role      string    `json:"role"`
	Text      string    `json:"text"`
	Quote     string    `json:"quote"`
	CreatedAt time.Time `json:"createdAt"`
	Retired   bool      `json:"retired,omitempty"`
}

// AddLesson guarda una lección aprobada por el humano. La cita es
// obligatoria: una lección cambia cómo trabaja la squad en adelante, y eso lo
// decide él.
func (s *Store) AddLesson(ctx context.Context, role, text, quote string) (Lesson, error) {
	text, quote = strings.TrimSpace(text), strings.TrimSpace(quote)
	switch {
	case text == "":
		return Lesson{}, errors.New("la lección está vacía")
	case quote == "":
		return Lesson{}, errors.New("falta la cita del humano: una lección la aprueba él, con sus palabras")
	}
	l := Lesson{Role: role, Text: text, Quote: quote, CreatedAt: time.UnixMilli(s.now().UnixMilli())}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO lessons (role, text, quote, created_at) VALUES (?, ?, ?, ?)`, role, text, quote, l.CreatedAt.UnixMilli())
	if err != nil {
		return l, err
	}
	l.ID, err = res.LastInsertId()
	return l, err
}

// Lessons devuelve las lecciones de un rol (de todos si role es vacío), de la
// más vieja a la más nueva. Con all, también las retiradas.
func (s *Store) Lessons(ctx context.Context, role string, all bool) ([]Lesson, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, role, text, quote, created_at, retired_at FROM lessons
		 WHERE (? = '' OR role = ?) AND (? OR retired_at = 0) ORDER BY id`, role, role, all)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Lesson{}
	for rows.Next() {
		var l Lesson
		var at, retired int64
		if err := rows.Scan(&l.ID, &l.Role, &l.Text, &l.Quote, &at, &retired); err != nil {
			return nil, err
		}
		l.CreatedAt, l.Retired = time.UnixMilli(at), retired != 0
		out = append(out, l)
	}
	return out, rows.Err()
}

// RetireLesson deja de enviar una lección en los encargos.
func (s *Store) RetireLesson(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE lessons SET retired_at = ? WHERE id = ? AND retired_at = 0`, s.now().UnixMilli(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fmt.Errorf("lección %d vigente: %w", id, ErrNotFound)
	}
	return nil
}
