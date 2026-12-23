package cli

import (
	"context"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BryanSuarez/squadron-ai/internal/config"
	"github.com/BryanSuarez/squadron-ai/internal/gate"
	"github.com/BryanSuarez/squadron-ai/internal/store"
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
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	claude, codex, skipped, err := scanUsage(ctx, s, *claudeDir, *codexDir, time.Now().Add(-*since))
	if err != nil {
		return err
	}
	if skipped == nil {
		skipped = []string{}
	}
	// skipped: registros que no se pudieron leer; su consumo no está contado.
	return a.print(map[string]any{"agentRuns": claude + codex, "claude": claude, "codex": codex, "skipped": skipped})
}

// scanUsage lee los registros de Claude Code y Codex modificados desde from y
// guarda el consumo de los agentes de la squad. Una carpeta vacía es la de
// siempre en HOME. Las instancias del hub escriben en las mismas carpetas.
func scanUsage(ctx context.Context, s *store.Store, claudeDir, codexDir string, from time.Time) (claude, codex int, skipped []string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return 0, 0, nil, err
	}
	if claudeDir == "" {
		claudeDir = filepath.Join(home, ".claude", "projects")
	}
	if codexDir == "" {
		codexDir = filepath.Join(home, ".codex", "sessions")
	}
	// Antes de leer: un registro que aparezca en medio queda para el próximo
	// escaneo en vez de borrarse sin reemplazo.
	read := append(usage.Logs(claudeDir, from), usage.Logs(codexDir, from)...)
	cl, skippedClaude, err := usage.ScanClaude(claudeDir, from)
	if err != nil {
		return 0, 0, nil, err
	}
	cx, skippedCodex, err := usage.ScanCodex(codexDir, from)
	if err != nil {
		return 0, 0, nil, err
	}
	// Un hilo de tech lead solo cuenta si su marca es de una tarea de esta
	// base: la misma referencia y el mismo instante de creación.
	foreign := func(r usage.Record) bool {
		if r.TaskStamp == 0 {
			return false
		}
		t, err := s.TaskByRef(ctx, r.Ref)
		return err != nil || t.CreatedAt.UnixMilli() != r.TaskStamp
	}
	cl, cx = slices.DeleteFunc(cl, foreign), slices.DeleteFunc(cx, foreign)
	skipped = append(skippedClaude, skippedCodex...)
	// De un registro que no se pudo leer se conserva lo que ya se sabía.
	read = slices.DeleteFunc(read, func(p string) bool {
		return slices.ContainsFunc(skipped, func(s string) bool { return strings.HasPrefix(s, p+": ") })
	})
	if err := s.ReplaceUsage(ctx, read, append(cl, cx...)); err != nil {
		return 0, 0, nil, err
	}
	return len(cl), len(cx), skipped, nil
}

// checkBudget frena una delegación cuando la tarea ya pasó su presupuesto.
// Antes lee los registros de los agentes desde que se creó la tarea: el tope
// se compara con lo gastado de verdad, no con el último sq usage scan. Si esa
// lectura falla, compara con lo último guardado y lo avisa en warning: un
// registro ilegible no debe trabar a la squad.
func checkBudget(ctx context.Context, c *config.Config, s *store.Store, t store.Task) (warning string, err error) {
	if c.Policy.TaskBudgetTokens == 0 && c.Policy.TaskBudgetUSD == 0 {
		return "", nil
	}
	if _, _, skipped, err := scanUsage(ctx, s, "", "", t.CreatedAt.Add(-time.Minute)); err != nil {
		warning = "no se pudo leer el consumo reciente de los agentes (" + err.Error() + "): el tope se comparó con el último sq usage scan"
	} else if len(skipped) > 0 {
		warning = fmt.Sprintf("%d registro(s) de agentes no se pudieron leer y su consumo no está contado (el primero: %s)", len(skipped), skipped[0])
	}
	spent, err := spend(ctx, c, s, t)
	if err != nil {
		return warning, err
	}
	reasons := c.Policy.OverBudget(spent.Tokens, spent.CostUSD, spent.Grants)
	if len(reasons) == 0 {
		return warning, nil
	}
	return warning, fmt.Errorf("%s: muestra al humano lo gastado (sq task show) y pide más presupuesto con sq gate propose -gate budget; cada aprobación suma otro tope",
		strings.Join(reasons, "; "))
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
		Runs         int     `json:"runs"`
		InputTokens  int64   `json:"inputTokens"`
		CachedTokens int64   `json:"cachedTokens"`
		OutputTokens int64   `json:"outputTokens"`
		Minutes      float64 `json:"minutes"`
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
	// Listas vacías como [] y no null: los agentes leen el JSON tal cual.
	if unpriced == nil {
		unpriced = []string{}
	}
	out := map[string]any{"rows": rows, "total": total, "costUsd": cost, "unpricedModels": unpriced}
	if len(rows) == 0 {
		out["rows"] = []any{}
	}
	return a.print(out)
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

// waiting es una propuesta pendiente tal como se le muestra al humano.
type waiting struct {
	store.PendingGate
	WaitingHours float64 `json:"waitingHours"`
	Answer       string  `json:"answer"`
}

// pendingForHuman arma la bandeja: qué espera respuesta, hace cuánto y con
// qué comando se registra la decisión.
func pendingForHuman(ctx context.Context, s *store.Store, older time.Duration, brief bool) ([]waiting, error) {
	pending, err := s.PendingGates(ctx)
	if err != nil {
		return nil, err
	}
	out := []waiting{}
	for _, p := range pending {
		age := time.Since(p.Since)
		if age < older {
			continue
		}
		if brief {
			p.Proposal = firstLine(strings.TrimSpace(p.Proposal))
		}
		out = append(out, waiting{
			PendingGate:  p,
			WaitingHours: math.Round(age.Hours()*10) / 10,
			Answer: fmt.Sprintf("sq gate approve|reject -task %d -gate %s -proposal %d -quote \"<palabras del humano>\"",
				p.Task, p.Gate, p.ProposalID),
		})
	}
	return out, nil
}

// gatePending es la bandeja del humano: todo lo que la squad le propuso y
// sigue sin respuesta, en todas las tareas. Sin esto una propuesta hecha en
// una corrida programada se queda esperando sin que nadie lo note.
func (a app) gatePending(ctx context.Context, args []string) error {
	fs := flags("gate pending")
	fs.String("config", "", "ruta de squadron.yaml (no se usa; se acepta por consistencia)")
	dbPath := fs.String("db", "", "ruta de la base")
	older := fs.Duration("older", 0, "solo lo que espera hace más de este lapso, por ejemplo 24h")
	brief := fs.Bool("brief", false, "solo la primera línea de cada propuesta")
	if err := parse(fs, args); err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	pending, err := pendingForHuman(ctx, s, *older, *brief)
	if err != nil {
		return err
	}
	out := map[string]any{"count": len(pending), "pending": pending}
	if len(pending) > 0 {
		out["oldestHours"] = pending[0].WaitingHours
		out["next"] = "muestra cada propuesta al humano y registra su respuesta con el comando de answer; nunca respondas por él"
	}
	return a.print(out)
}
