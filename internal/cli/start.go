package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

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
	by := fs.String("by", "", "quién la toma: proveedor/modelo; su revisión la hace otro proveedor")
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
	// Una tarea que QA devolvió vuelve a empezar con su historia.
	if t, err = moveVia(ctx, s, t, "la squad toma la tarea", task.Queued, task.Analyzing); err != nil {
		return err
	}
	criteria, err := s.Criteria(ctx, t.ID)
	if err != nil {
		return err
	}
	previous, err := s.CrossReviews(ctx, t.ID)
	if err != nil {
		return err
	}
	lessons, err := s.Lessons(ctx, "", false)
	if err != nil {
		return err
	}
	learned := []string{}
	for _, l := range lessons {
		learned = append(learned, l.Text)
	}
	warning, err := track(ctx, c, s, t, store.ProgressEntry{Step: codeSteps[0].id, Actor: *by})
	if err != nil {
		return err
	}
	gates := gate.ForType(c, t.Kind, t.Type)
	out := map[string]any{
		"start": true, "resumed": !created, "task": t, "issue": issue,
		"writesCode": gate.TypeWritesCode(c, t.Type),
		// Vacío o solo deploy: la squad trabaja hasta terminar sin preguntar.
		"gates": append([]gate.Gate{}, gates...), "autonomy": gate.Levels[c.TaskTypes[t.Type].Autonomy],
		"repos":     discover(ctx, c),
		"reviewers": reviewers(c),
		// Lo que el humano corrigió antes, y lo que ya se revisó de esta tarea.
		"lessons": learned, "reviews": previous, "criteria": criteria,
	}
	if c.Linear.AsksToComment() && c.TaskTypes[t.Type].Autonomy >= gate.Continuous {
		warning = "linear.comments: ask pide aprobar cada comentario: el avance no se ve en Linear y el cierre va a esperar al humano. En modo continuo usa linear.comments: auto"
	}
	warn(out, warning)
	return a.print(out)
}

// cannotStart dice por qué la squad no debe tomar la tarea, o "".
func cannotStart(c *config.Config, t linear.Target) string {
	if !t.Mine {
		return t.Identifier + " no está asignada a ti en Linear: sq solo toma tus tareas"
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

// reviewers son los modelos que contrastan y revisan el trabajo propio: el
// perfil cross o, si no está, review.
func reviewers(c *config.Config) []reviewer {
	list := c.Profiles["cross"]
	if len(list) == 0 {
		list = c.Profiles["review"]
	}
	out := []reviewer{}
	for _, s := range list {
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
	warning, err := track(ctx, c, s, t, store.ProgressEntry{Step: "build", Note: "en " + strings.ReplaceAll(*names, ",", ", ")})
	if err != nil {
		return err
	}
	out := map[string]any{"worktrees": trees, "thread": t.Thread}
	warn(out, warning)
	return a.print(out)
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
