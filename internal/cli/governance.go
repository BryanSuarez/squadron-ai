package cli

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/BryanSuarez/squadron-ai/internal/gate"
	"github.com/BryanSuarez/squadron-ai/internal/usage"
)

func (a app) taskClassify(ctx context.Context, args []string) error {
	fs := flags("task classify")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	id := fs.Int64("id", 0, "id de la tarea")
	typ := fs.String("type", "", "tipo de entregable")
	note := fs.String("note", "", "por qué es de ese tipo")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "id", "type", "note"); err != nil {
		return err
	}
	c, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	tt, err := c.TaskType(*typ)
	if err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	t, err := s.ClassifyTask(ctx, *id, *typ, *note)
	if err != nil {
		return err
	}
	return a.print(map[string]any{
		"task":     t,
		"roles":    tt.Roles,
		"autonomy": map[string]any{"level": tt.Autonomy, "meaning": gate.Levels[tt.Autonomy]},
		"gates":    gate.ForType(c, t.Kind, t.Type),
	})
}

func (a app) gatePropose(ctx context.Context, args []string) error {
	fs := flags("gate propose")
	fs.String("config", "", "ruta de squadron.yaml (no se usa; se acepta por consistencia)")
	dbPath := fs.String("db", "", "ruta de la base")
	id := fs.Int64("task", 0, "id de la tarea")
	g := fs.String("gate", "", "compuerta")
	file := fs.String("file", "-", "propuesta para el humano; - = stdin")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "task", "gate"); err != nil {
		return err
	}
	gt, err := gate.Parse(*g)
	if err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	proposal, err := readInput(a.stdin, *file)
	if err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	pid, err := s.ProposeGate(ctx, *id, gt, string(proposal))
	if err != nil {
		return err
	}
	return a.print(map[string]any{"task": *id, "gate": gt, "status": "pending", "proposalId": pid,
		"next": fmt.Sprintf("muestra la propuesta al humano y registra su respuesta con sq gate approve|reject -proposal %d", pid)})
}

func (a app) gateDecide(ctx context.Context, args []string, approved bool) error {
	name := "gate reject"
	if approved {
		name = "gate approve"
	}
	fs := flags(name)
	fs.String("config", "", "ruta de squadron.yaml (no se usa; se acepta por consistencia)")
	dbPath := fs.String("db", "", "ruta de la base")
	id := fs.Int64("task", 0, "id de la tarea")
	g := fs.String("gate", "", "compuerta")
	quote := fs.String("quote", "", "palabras exactas del humano")
	proposal := fs.Int64("proposal", 0, "id de la propuesta que vio el humano; si ya no es la vigente, no se registra")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "task", "gate", "quote"); err != nil {
		return err
	}
	gt, err := gate.Parse(*g)
	if err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	if err := s.DecideGate(ctx, *id, gt, approved, *quote, *proposal); err != nil {
		return err
	}
	st, err := s.GateStatus(ctx, *id)
	if err != nil {
		return err
	}
	return a.print(map[string]any{"task": *id, "gates": st})
}

func (a app) gateStatus(ctx context.Context, args []string) error {
	fs := flags("gate status")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	id := fs.Int64("task", 0, "id de la tarea")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "task"); err != nil {
		return err
	}
	c, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	t, err := s.Task(ctx, *id)
	if err != nil {
		return err
	}
	st, err := s.GateStatus(ctx, *id)
	if err != nil {
		return err
	}
	level := 0
	if tt, ok := c.TaskTypes[t.Type]; ok {
		level = tt.Autonomy
	}
	return a.print(map[string]any{"task": t, "level": level, "required": gate.ForType(c, t.Kind, t.Type), "status": st})
}

func (a app) usageScan(ctx context.Context, args []string) error {
	fs := flags("usage scan")
	dbPath := fs.String("db", "", "ruta de la base")
	since := fs.Duration("since", 48*time.Hour, "leer registros modificados en este lapso")
	claudeDir := fs.String("claude-dir", "", "registros de Claude (por defecto ~/.claude/projects)")
	codexDir := fs.String("codex-dir", "", "registros de Codex (por defecto ~/.codex/sessions)")
	if err := parse(fs, args); err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if *claudeDir == "" {
		*claudeDir = filepath.Join(home, ".claude", "projects")
	}
	if *codexDir == "" {
		*codexDir = filepath.Join(home, ".codex", "sessions")
	}
	from := time.Now().Add(-*since)
	claude, err := usage.ScanClaude(*claudeDir, from)
	if err != nil {
		return err
	}
	codex, err := usage.ScanCodex(*codexDir, from)
	if err != nil {
		return err
	}
	recs := append(claude, codex...)
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	if err := s.SaveUsage(ctx, recs); err != nil {
		return err
	}
	return a.print(map[string]any{"agentRuns": len(recs), "claude": len(claude), "codex": len(codex)})
}

func (a app) usageReport(ctx context.Context, args []string) error {
	fs := flags("usage report")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml (para valorizar el consumo)")
	dbPath := fs.String("db", "", "ruta de la base")
	ref := fs.String("ref", "", "tarea, por ejemplo AI-611; vacío = todas")
	if err := parse(fs, args); err != nil {
		return err
	}
	c, err := optionalConfig(*cfgPath)
	if err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	rows, err := s.Usage(ctx, *ref)
	if err != nil {
		return err
	}
	var total struct {
		Runs                                    int
		InputTokens, CachedTokens, OutputTokens int64
		Minutes                                 float64
	}
	// costUsd suma solo los modelos con precio en pricing; los demás van en
	// unpricedModels para que nadie confunda "sin precio" con "gratis".
	var cost float64
	var unpriced []string
	for _, r := range rows {
		total.Runs += r.Runs
		total.InputTokens += r.InputTokens
		total.CachedTokens += r.CachedTokens
		total.OutputTokens += r.OutputTokens
		total.Minutes += r.Minutes
		if usd, ok := c.Cost(r.Model, r.InputTokens, r.CachedTokens, r.OutputTokens); ok {
			cost += usd
		} else if !slices.Contains(unpriced, r.Model) {
			unpriced = append(unpriced, r.Model)
		}
	}
	slices.Sort(unpriced)
	return a.print(map[string]any{"rows": rows, "total": total, "costUsd": cost, "unpricedModels": unpriced})
}

func (a app) trust(ctx context.Context, args []string) error {
	fs := flags("trust")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	if err := parse(fs, args); err != nil {
		return err
	}
	c, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	decisions, err := s.Decisions(ctx)
	if err != nil {
		return err
	}
	byType := map[string][]bool{}
	for _, d := range decisions {
		byType[d.TaskType] = append(byType[d.TaskType], d.Approved)
	}
	var out []gate.Trust
	for _, name := range slices.Sorted(maps.Keys(c.TaskTypes)) {
		out = append(out, gate.Assess(name, c.TaskTypes[name].Autonomy, byType[name]))
	}
	return a.print(out)
}
