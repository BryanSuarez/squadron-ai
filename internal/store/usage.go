package store

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/BryanSuarez/squadron-ai/internal/usage"
)

// SaveUsage guarda o actualiza el consumo de cada agente; un registro que
// siguió creciendo se reemplaza por su versión más nueva.
func (s *Store) SaveUsage(ctx context.Context, recs []usage.Record) error {
	return s.ReplaceUsage(ctx, nil, recs)
}

// ReplaceUsage guarda el consumo y además borra lo que un escaneo anterior le
// cobró a una tarea por uno de los registros en read y el de ahora ya no: un
// hilo que resultó no dirigir la tarea dejaría su gasto para siempre.
func (s *Store) ReplaceUsage(ctx context.Context, read []string, recs []usage.Record) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if len(read) > 0 {
		if err := dropLeads(ctx, tx, read); err != nil {
			return err
		}
	}
	for _, r := range recs {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO usage (source, provider, model, role, ref, calls, input_tokens, cached_tokens, output_tokens, started_at, finished_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT (source) DO UPDATE SET model = excluded.model, role = excluded.role, ref = excluded.ref, calls = excluded.calls,
			   input_tokens = excluded.input_tokens, cached_tokens = excluded.cached_tokens,
			   output_tokens = excluded.output_tokens, finished_at = excluded.finished_at`,
			r.Source, r.Provider, r.Model, r.Role, r.Ref, r.Calls, r.InputTokens, r.CachedTokens, r.OutputTokens,
			r.StartedAt.UnixMilli(), r.FinishedAt.UnixMilli())
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// dropLeads borra el consumo de tech lead que salió de los registros en read.
func dropLeads(ctx context.Context, tx *sql.Tx, read []string) error {
	again := make(map[string]bool, len(read))
	for _, p := range read {
		again[p] = true
	}
	rows, err := tx.QueryContext(ctx, `SELECT source FROM usage WHERE role = ?`, usage.LeadRole)
	if err != nil {
		return err
	}
	defer rows.Close()
	var stale []string
	for rows.Next() {
		var source string
		if err := rows.Scan(&source); err != nil {
			return err
		}
		if path, _, ok := strings.Cut(source, usage.LeadSource); ok && again[path] {
			stale = append(stale, source)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, source := range stale {
		if _, err := tx.ExecContext(ctx, `DELETE FROM usage WHERE source = ?`, source); err != nil {
			return err
		}
	}
	return nil
}

// UsageRow es el consumo agregado de un rol con un modelo.
type UsageRow struct {
	Ref          string        `json:"ref"`
	Role         string        `json:"role"`
	Provider     string        `json:"provider"`
	Model        string        `json:"model"`
	Runs         int           `json:"runs"`
	Calls        int           `json:"calls"`
	InputTokens  int64         `json:"inputTokens"`
	CachedTokens int64         `json:"cachedTokens"`
	OutputTokens int64         `json:"outputTokens"`
	Duration     time.Duration `json:"-"`
	Minutes      float64       `json:"minutes"`
}

// Usage agrega el consumo por tarea, rol y modelo. ref vacío = todas.
func (s *Store) Usage(ctx context.Context, ref string) ([]UsageRow, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT ref, role, provider, model, count(*), sum(calls), sum(input_tokens), sum(cached_tokens), sum(output_tokens),
		        sum(finished_at - started_at)
		 FROM usage WHERE ? = '' OR ref = ?
		 GROUP BY ref, role, provider, model ORDER BY ref, sum(output_tokens) DESC`, ref, ref)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UsageRow
	for rows.Next() {
		var u UsageRow
		var ms int64
		if err := rows.Scan(&u.Ref, &u.Role, &u.Provider, &u.Model, &u.Runs, &u.Calls, &u.InputTokens, &u.CachedTokens, &u.OutputTokens, &ms); err != nil {
			return nil, err
		}
		u.Duration = time.Duration(ms) * time.Millisecond
		u.Minutes = float64(ms) / 60000
		out = append(out, u)
	}
	return out, rows.Err()
}
