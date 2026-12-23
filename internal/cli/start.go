package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/BryanSuarez/squadron-ai/internal/config"
	"github.com/BryanSuarez/squadron-ai/internal/gate"
	"github.com/BryanSuarez/squadron-ai/internal/linear"
	"github.com/BryanSuarez/squadron-ai/internal/models"
	"github.com/BryanSuarez/squadron-ai/internal/repos"
	"github.com/BryanSuarez/squadron-ai/internal/store"
	"github.com/BryanSuarez/squadron-ai/internal/task"
)

// start junta en una sola llamada todo lo que un agente necesita para tomar
// una tarea de Linear: antes eran siete comandos y dos minutos de espera.
func (a app) start(ctx context.Context, args []string) error {
	fs := flags("start")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	ref := fs.String("ref", "", "identificador de la tarea, por ejemplo AI-611")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "ref"); err != nil {
		return err
	}
	c, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	cl, err := linearClient(c)
	if err != nil {
		return err
	}
	target, err := cl.Target(ctx, *ref)
	if err != nil {
		return err
	}
	if why := cannotStart(c, target); why != "" {
		return a.print(map[string]any{"start": false, "why": why, "url": target.URL})
	}
	issue, err := cl.Issue(ctx, target.Identifier, true)
	if err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	t, created, err := s.AddTask(ctx, task.KindIssue, issue.Identifier, issue.Title, "")
	if err != nil {
		return err
	}
	if t.Type == "" {
		if t, err = s.ClassifyTask(ctx, t.ID, guessType(issue), "deducido del título y las etiquetas"); err != nil {
			return err
		}
	}
	// Una tarea que QA devolvió, o que se bloqueó y ya tiene respuesta,
	// vuelve a empezar con su historia.
	if t, err = moveVia(ctx, s, t, "la squad toma la tarea", task.Queued, task.Analyzing); err != nil {
		return err
	}
	gates := gate.ForType(c, t.Kind, t.Type)
	return a.print(map[string]any{
		"start": true, "resumed": !created, "task": t, "issue": issue,
		"writesCode": gate.TypeWritesCode(c, t.Type),
		// Vacío o solo deploy: la squad trabaja hasta terminar sin preguntar.
		"gates": append([]gate.Gate{}, gates...), "autonomy": gate.Levels[c.TaskTypes[t.Type].Autonomy],
		"repos":     discover(ctx, c),
		"reviewers": reviewers(c),
	})
}

// cannotStart dice por qué la squad no debe tomar la tarea, o "".
func cannotStart(c *config.Config, t linear.Target) string {
	if !t.Mine {
		return t.Identifier + " no está asignada a ti en Linear: sq solo toma tus tareas"
	}
	// Antes que nada: cada equipo ordena su tablero a su manera, y bloqueada
	// puede quedar antes o después de terminada.
	if strings.EqualFold(t.State.Name, c.Linear.BlockedState) {
		return t.Identifier + " está bloqueada: vuelve a ponerla en curso cuando tenga respuesta"
	}
	done, err := t.Find(c.Linear.FinishedState)
	if t.State.Type == "completed" || t.State.Type == "canceled" || t.State.Type == "duplicate" || (err == nil && t.Ahead(done)) {
		return fmt.Sprintf("%s ya está en %s", t.Identifier, t.State.Name)
	}
	return ""
}

// guessType deduce el entregable. La etiqueta del título manda: una tarea
// [Spike] pide un informe aunque sus criterios hablen de pantallas. El agente
// puede corregirlo con sq task classify.
func guessType(is linear.Issue) string {
	text := strings.ToLower(is.Title + " " + strings.Join(is.Labels, " "))
	has := func(words ...string) bool {
		return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(text, w) })
	}
	switch {
	case has("spike", "investiga", "[análisis]", "[analisis]", "[informe]"):
		return "report"
	case has("[bug]", "bug", "hotfix"):
		return "bug"
	default:
		return "code"
	}
}

// reviewer es un candidato para la revisión cruzada, listo para el target de
// delegate_task.
type reviewer struct {
	Provider string `json:"providerInstanceId"`
	Model    string `json:"model"`
	Effort   string `json:"effort,omitempty"`
}

func reviewers(c *config.Config) []reviewer {
	out := []reviewer{}
	for _, s := range c.Profiles["review"] {
		if cand, err := models.ParseCandidate(s); err == nil {
			out = append(out, reviewer{cand.Provider, cand.Model, cand.Effort})
		}
	}
	return out
}

func discover(ctx context.Context, c *config.Config) []repos.Repo {
	return repos.Discover(ctx, c.Repos.Expanded(), c.Review.InScope)
}

func (a app) repoList(ctx context.Context, args []string) error {
	fs := flags("repo list")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	if err := parse(fs, args); err != nil {
		return err
	}
	c, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	return a.print(discover(ctx, c))
}

func (a app) repoPrepare(ctx context.Context, args []string) error {
	fs := flags("repo prepare")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	id := fs.Int64("task", 0, "id de la tarea")
	names := fs.String("repo", "", "repos separados por coma: nombre u owner/nombre")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "task", "repo"); err != nil {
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
	if t.Kind != task.KindIssue {
		return fmt.Errorf("%s es la revisión de un PR: no se trabaja en su código", t.Ref)
	}
	st, err := s.GateStatus(ctx, t.ID)
	if err != nil {
		return err
	}
	// Preparar un repo es empezar a construir: pasa por las mismas reglas.
	if err := gate.CheckMove(c, t.Kind, t.Type, task.Implementing, st); err != nil {
		return fmt.Errorf("tarea %s: %w", t.Ref, err)
	}
	all := discover(ctx, c)
	var chosen []repos.Repo
	for _, name := range splitList(*names) {
		i := slices.IndexFunc(all, func(r repos.Repo) bool {
			return strings.EqualFold(r.Repo, name) || strings.EqualFold(r.Name(), name)
		})
		if i < 0 {
			return fmt.Errorf("no encuentro el repo %q en %s: clónalo ahí o agrega su carpeta en repos.dirs", name, strings.Join(c.Repos.Dirs, ", "))
		}
		chosen = append(chosen, all[i])
	}
	home, err := config.Home()
	if err != nil {
		return err
	}
	var trees []repos.Worktree
	for _, r := range chosen {
		w, err := repos.Prepare(ctx, r, filepath.Join(home, "worktrees"), t.Ref, t.Title)
		if err != nil {
			return err
		}
		trees = append(trees, w)
	}
	if t, err = moveVia(ctx, s, t, "trabaja en "+*names, task.Planning, task.Implementing); err != nil {
		return err
	}
	return a.print(map[string]any{"worktrees": trees, "thread": t.Thread})
}

// maxQuestion mantiene la pregunta respondible desde el teléfono.
const maxQuestion = 1200

// linearAsk deja una pregunta en la tarea y la marca bloqueada. La respuesta
// llega por el mismo camino que el trabajo: alguien contesta en Linear, la
// vuelve a poner en curso y la squad la retoma. Mientras tanto no hay ningún
// agente esperando.
func (a app) linearAsk(ctx context.Context, args []string) error {
	fs := flags("linear ask")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	id := fs.Int64("task", 0, "id de la tarea")
	file := fs.String("file", "-", "pregunta en Markdown; - = stdin")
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
	if c.Linear.BlockedState == "" {
		return errors.New("define linear.blocked_state: el estado de Linear para una tarea que espera respuesta")
	}
	text, err := readInput(a.stdin, *file)
	if err != nil {
		return err
	}
	question := strings.TrimSpace(string(text))
	if n := utf8.RuneCountInString(question); n == 0 || n > maxQuestion {
		return fmt.Errorf("la pregunta tiene %d caracteres: escribe entre 1 y %d", n, maxQuestion)
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	t, target, err := a.ownIssue(ctx, c, s, *id)
	if err != nil {
		return err
	}
	blocked, err := target.Find(c.Linear.BlockedState)
	if err != nil {
		return err
	}
	body := fmt.Sprintf("❓ **La squad necesita una respuesta para seguir (SquadronAI)**\n\n%s\n\nResponde en un comentario y vuelve a poner la tarea en curso: se retoma sola.\n", question)
	if c.Linear.AsksToComment() {
		why := []string{"el comentario sale con tu cuenta de Linear y lo lee todo el equipo (linear.comments: ask)"}
		if ok, err := a.awaitPublish(ctx, s, *dbPath, t, body, why, "sq linear ask con la misma pregunta"); !ok {
			return err
		}
	}
	cl, err := linearClient(c)
	if err != nil {
		return err
	}
	url, created, err := cl.Comment(ctx, target.ID, body)
	if err != nil {
		return fmt.Errorf("preguntar en %s: %w", t.Ref, err)
	}
	if target.State.ID != blocked.ID {
		if err := cl.Move(ctx, target.ID, blocked); err != nil {
			return fmt.Errorf("la pregunta quedó en %s, pero no se pudo mover a %s (repite el comando): %w", t.Ref, blocked.Name, err)
		}
	}
	if _, err := moveVia(ctx, s, t, "espera respuesta en Linear", task.AwaitingHuman); err != nil {
		return err
	}
	return a.print(map[string]any{"asked": true, "commented": created, "commentUrl": url, "state": blocked.Name,
		"next": "termina aquí: la tarea se retoma sola cuando respondan y la vuelvan a poner en curso", "thread": t.Thread})
}

// ownIssue trae una tarea de Linear de sq y comprueba que sea del dev.
func (a app) ownIssue(ctx context.Context, c *config.Config, s *store.Store, id int64) (store.Task, linear.Target, error) {
	t, err := s.Task(ctx, id)
	if err != nil {
		return t, linear.Target{}, err
	}
	if t.Kind != task.KindIssue {
		return t, linear.Target{}, fmt.Errorf("%s es la revisión de un PR, no una tarea de Linear", t.Ref)
	}
	cl, err := linearClient(c)
	if err != nil {
		return t, linear.Target{}, err
	}
	target, err := cl.Target(ctx, t.Ref)
	if err == nil && !target.Mine {
		err = fmt.Errorf("%s no está asignada a ti en Linear: sq solo toca tus tareas", t.Ref)
	}
	return t, target, err
}
