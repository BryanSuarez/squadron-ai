package cli

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BryanSuarez/squadron-ai/internal/config"
	"github.com/BryanSuarez/squadron-ai/internal/gate"
	"github.com/BryanSuarez/squadron-ai/internal/github"
	"github.com/BryanSuarez/squadron-ai/internal/result"
	"github.com/BryanSuarez/squadron-ai/internal/review"
	"github.com/BryanSuarez/squadron-ai/internal/store"
	"github.com/BryanSuarez/squadron-ai/internal/task"
)

// Toda escritura en GitHub pasa por estos comandos, no por gh directo: así
// sq puede negarse a publicar sin la revisión cruzada, sin la aprobación del
// humano o con checks en rojo. Cada decisión se toma con la lectura de
// GitHub de ese momento, no con la foto guardada por un sync anterior.

const reviewType = "review"

// ghClient arma el cliente de GitHub. Si review.bot_token_env apunta a una
// variable con token, las revisiones salen de esa cuenta de servicio.
func (a app) ghClient(c *config.Config) (*github.Client, string) {
	if name := c.Review.BotTokenEnv; name != "" {
		if tok := os.Getenv(name); tok != "" {
			return github.New(a.gh, []string{"GH_TOKEN=" + tok}).Ignoring(c.Repos.IgnoredChecks), "bot"
		}
	}
	return github.New(a.gh, nil).Ignoring(c.Repos.IgnoredChecks), "humano"
}

// errReviewOff: esta instalación no revisa PRs.
var errReviewOff = errors.New("la revisión de PRs está apagada en esta instalación: la detona solo el tech lead de la squad, cuando le piden revisión. Pídele revisión a tu tech lead; si el tech lead eres tú, pon review.enabled: true en tu squadron.yaml")

// loadReviewConfig carga la configuración para un comando que revisa PRs y lo
// rechaza si la revisión está apagada. Así un dev puede instalar sq para sus
// tareas y sus PRs sin que su máquina revise, publique ni mergee el PR de un
// compañero que le pidió revisión: eso le toca a la squad del tech lead.
func loadReviewConfig(path string) (*config.Config, error) {
	c, err := loadConfig(path)
	if err != nil {
		return nil, err
	}
	if !c.Review.Enabled {
		return nil, errReviewOff
	}
	return c, nil
}

func reviewMode(c *config.Config) string {
	if c.Review.Calibrating() {
		return config.ReviewCalibration
	}
	return config.ReviewPublish
}

// prInput junta lo que review necesita para decidir sobre una tarea.
func prInput(ctx context.Context, c *config.Config, s *store.Store, t store.Task, sp store.StoredPR) (review.Input, error) {
	verdicts, err := s.Verdicts(ctx, t.ID)
	if err != nil {
		return review.Input{}, err
	}
	spoke, err := s.SpokeOn(ctx, t.ID, sp.PR.HeadSHA)
	if err != nil {
		return review.Input{}, err
	}
	spent, err := spend(ctx, c, s, t)
	if err != nil {
		return review.Input{}, err
	}
	plan, err := s.Plan(ctx, t.ID, sp.PR.HeadSHA)
	if err != nil {
		return review.Input{}, err
	}
	return review.Input{
		PR:           sp.PR,
		Linked:       sp.Linked,
		Round:        review.RoundPlanned(verdicts, sp.PR.HeadSHA, len(plan)),
		Spoke:        spoke,
		CostUSD:      spent.CostUSD,
		Tokens:       spent.Tokens,
		BudgetGrants: spent.Grants,
		Policy:       c.Policy,
		Review:       c.Review,
		MergeGate:    slices.Contains(gate.ForType(c, t.Kind, t.Type), gate.Merge),
	}, nil
}

// prTask carga una tarea de revisión de PR con su foto.
func prTask(ctx context.Context, s *store.Store, id int64) (store.Task, store.StoredPR, error) {
	t, err := s.Task(ctx, id)
	if err != nil {
		return t, store.StoredPR{}, err
	}
	if t.Kind != task.KindPRReview {
		return t, store.StoredPR{}, fmt.Errorf("%w: la tarea %d (%s) no es una revisión de PR", errUsage, id, t.Ref)
	}
	sp, err := s.PullRequest(ctx, id)
	return t, sp, err
}

// refresh lee el PR en GitHub, guarda la foto y devuelve esa misma lectura.
// No se relee de la base: otro sync podría haber guardado una foto vieja en
// el medio.
func refresh(ctx context.Context, c *config.Config, s *store.Store, gh *github.Client, t store.Task) (store.StoredPR, error) {
	repo, n, err := github.ParseRef(t.Ref)
	if err != nil {
		return store.StoredPR{}, err
	}
	pr, err := gh.PullRequest(ctx, repo, n)
	if err != nil {
		return store.StoredPR{}, err
	}
	linked := review.FindIssue(c.Review.IssueKeys, pr.Title, pr.HeadRef, pr.Body)
	if err := s.SavePR(ctx, t.ID, pr, linked); err != nil {
		return store.StoredPR{}, err
	}
	return store.StoredPR{PR: pr, Linked: linked, SyncedAt: time.Now()}, nil
}

// moveVia lleva la tarea por los estados indicados, saltando los que ya
// pasó o los que el flujo no permite desde donde está.
func moveVia(ctx context.Context, s *store.Store, t store.Task, note string, states ...task.State) (store.Task, error) {
	for _, st := range states {
		if t.State == st || task.CanTransition(t.State, st) != nil {
			continue
		}
		var err error
		if t, err = s.MoveTask(ctx, t.ID, st, note); err != nil {
			return t, err
		}
	}
	return t, nil
}

// finishMerge cierra la tarea cuando GitHub confirma el merge de la squad.
// Es idempotente: lo llaman sq pr merge y sq pr sync, en cualquier orden.
func finishMerge(ctx context.Context, c *config.Config, s *store.Store, t store.Task, pr github.PR, human bool) error {
	merged, err := s.HasAction(ctx, t.ID, store.ActionMerged)
	if err != nil {
		return err
	}
	if !merged {
		verdicts, err := s.Verdicts(ctx, t.ID)
		if err != nil {
			return err
		}
		if err := s.AddPRAction(ctx, store.PRAction{TaskID: t.ID, Round: review.RoundFor(verdicts, pr.HeadSHA).Number,
			Action: store.ActionMerged, Human: human, HeadSHA: pr.HeadSHA, Detail: pr.Title}); err != nil {
			return err
		}
	}
	if t.State == task.Done {
		return nil
	}
	if t, err = moveVia(ctx, s, t, "aprobado por la revisión cruzada", task.Reviewing); err != nil {
		return err
	}
	st, err := s.GateStatus(ctx, t.ID)
	if err != nil {
		return err
	}
	if err := gate.CheckMove(c, t.Kind, t.Type, task.Done, st); err != nil {
		return fmt.Errorf("mergeado en GitHub, pero la tarea no pudo cerrarse: %w", err)
	}
	_, err = s.MoveTask(ctx, t.ID, task.Done, "squash and merge confirmado por GitHub")
	return err
}

// queueItem es una fila de la cola de revisión.
type queueItem struct {
	Task      int64     `json:"task"`
	Ref       string    `json:"ref"`
	URL       string    `json:"url"`
	Title     string    `json:"title"`
	Author    string    `json:"author"`
	Linked    string    `json:"linkedIssue,omitempty"`
	Lines     int       `json:"lines"`
	Files     int       `json:"files"`
	CI        string    `json:"ci"`
	Round     int       `json:"round"`
	Group     string    `json:"group,omitempty"` // mismo autor y rama en varios repos
	CreatedAt time.Time `json:"createdAt"`
	review.Assessment
	head string
}

// Orden de la cola: primero lo que destraba a alguien con menos trabajo.
var nextOrder = []string{review.NextMerge, review.NextPost, review.NextAskHuman, review.NextReview,
	review.NextWaitCI, review.NextWaitAuthor}

func (a app) prSync(ctx context.Context, args []string) error {
	fs := flags("pr sync")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	if err := parse(fs, args); err != nil {
		return err
	}
	c, err := loadReviewConfig(*cfgPath)
	if err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	gh, identity := a.ghClient(c)

	requested, err := gh.ReviewRequested(ctx)
	if err != nil {
		return err
	}
	var refs []string
	for _, p := range requested {
		refs = append(refs, p.Ref())
	}
	open, err := s.OpenPRTasks(ctx)
	if err != nil {
		return err
	}
	for _, t := range open {
		if !slices.Contains(refs, t.Ref) {
			refs = append(refs, t.Ref)
		}
	}

	type failure struct {
		Ref   string `json:"ref"`
		Error string `json:"error"`
	}
	type closedPR struct {
		Task  int64  `json:"task"`
		Ref   string `json:"ref"`
		State string `json:"state"`
		Note  string `json:"note"`
	}
	// Listas vacías como [] y no null: los agentes leen el JSON tal cual.
	queue, closed, failures, outOfScope := []queueItem{}, []closedPR{}, []failure{}, []string{}
	for _, ref := range refs {
		// Fuera de review.orgs y review.repos no se lee ni el PR: su título y
		// su diff los escribe alguien que la squad no conoce.
		if repo, _, _ := strings.Cut(ref, "#"); !c.Review.InScope(repo) {
			outOfScope = append(outOfScope, ref)
			continue
		}
		item, gone, err := a.syncOne(ctx, c, s, gh, ref)
		switch {
		case err != nil:
			failures = append(failures, failure{ref, err.Error()})
		case gone != nil:
			closed = append(closed, closedPR{gone.ID, gone.Ref, item.Next, strings.Join(item.Why, "; ")})
		default:
			queue = append(queue, item)
		}
	}

	// Una misma feature repartida en varios repos se revisa junta.
	groups := map[string]int{}
	for _, it := range queue {
		groups[it.Author+":"+it.head]++
	}
	for i, it := range queue {
		if key := it.Author + ":" + it.head; groups[key] > 1 {
			queue[i].Group = key
		}
	}
	slices.SortStableFunc(queue, func(x, y queueItem) int {
		if d := slices.Index(nextOrder, x.Next) - slices.Index(nextOrder, y.Next); d != 0 {
			return d
		}
		return x.CreatedAt.Compare(y.CreatedAt)
	})
	out := map[string]any{
		"mode":       reviewMode(c),
		"identity":   identity,
		"queue":      queue,
		"closed":     closed,
		"errors":     failures,
		"outOfScope": outOfScope,
	}
	if !c.Review.Scoped() {
		out["warning"] = unscopedReview
	}
	// Lo que espera respuesta del humano sale en cada corrida: una propuesta
	// hecha hace días no debe depender de que alguien se acuerde de ella.
	waitingOnHuman, err := pendingForHuman(ctx, s, 0, true)
	if err != nil {
		return err
	}
	out["waitingOnHuman"] = waitingOnHuman
	if err := a.print(out); err != nil {
		return err
	}
	// Si no se pudo leer ningún PR (gh sin sesión, sin red), la corrida no
	// puede pasar por buena con una cola vacía.
	if len(failures) > 0 && len(queue)+len(closed) == 0 {
		return errReported
	}
	return nil
}

// unscopedReview avisa que la revisión no tiene límite de organizaciones.
const unscopedReview = "la revisión no está limitada a tus organizaciones: cualquier PR que te pida revisión entra a la cola; pon review.orgs o review.repos en tu squadron.yaml"

// syncOne sincroniza un PR. Si ya no está abierto, cierra la tarea y la
// devuelve en gone: como done si fue un merge de la squad, como closed si
// pasó fuera de ella.
func (a app) syncOne(ctx context.Context, c *config.Config, s *store.Store, gh *github.Client, ref string) (queueItem, *store.Task, error) {
	repo, n, err := github.ParseRef(ref)
	if err != nil {
		return queueItem{}, nil, err
	}
	pr, err := gh.PullRequest(ctx, repo, n)
	if err != nil {
		return queueItem{}, nil, err
	}
	t, _, err := s.AddTask(ctx, task.KindPRReview, ref, pr.Title, repo)
	if err != nil {
		return queueItem{}, nil, err
	}
	if t.Type == "" {
		if _, ok := c.TaskTypes[reviewType]; ok {
			if t, err = s.ClassifyTask(ctx, t.ID, reviewType, "PR del equipo"); err != nil {
				return queueItem{}, nil, err
			}
		}
	}
	linked := review.FindIssue(c.Review.IssueKeys, pr.Title, pr.HeadRef, pr.Body)
	if err := s.SavePR(ctx, t.ID, pr, linked); err != nil {
		return queueItem{}, nil, err
	}
	if pr.State != "OPEN" {
		gone := func(note string) (queueItem, *store.Task, error) {
			return queueItem{Assessment: review.Assessment{Next: pr.State, Why: []string{note}}}, &t, nil
		}
		// El merge es de la squad solo si ella lo pidió sobre este mismo
		// commit: si su intento falló y luego alguien empujó y mergeó a mano,
		// no se cuenta como suyo. Quién lo autorizó sale de ese pedido.
		req, requested, err := s.LastAction(ctx, t.ID, pr.HeadSHA, store.ActionMergeRequested)
		if err != nil {
			return queueItem{}, nil, err
		}
		switch {
		case t.State.Closed():
			return gone("ya estaba cerrado")
		case pr.State == "MERGED" && requested:
			// Si la tarea no puede cerrarse como mergeada por la squad (una
			// compuerta quedó sin aprobar), se cierra como mergeada fuera:
			// no puede quedar abierta para siempre.
			if err := finishMerge(ctx, c, s, t, pr, req.Human); err == nil {
				return gone("mergeado por la squad")
			}
		}
		note := "cerrado en GitHub"
		if pr.State == "MERGED" {
			note = "mergeado en GitHub por " + pr.MergedBy
		}
		if t, err = s.MoveTask(ctx, t.ID, task.Closed, note); err != nil {
			return queueItem{}, nil, err
		}
		return gone(note)
	}
	if t.State == task.Closed {
		if t, err = s.MoveTask(ctx, t.ID, task.Queued, "reabierto en GitHub"); err != nil {
			return queueItem{}, nil, err
		}
	}
	in, err := prInput(ctx, c, s, t, store.StoredPR{PR: pr, Linked: linked})
	if err != nil {
		return queueItem{}, nil, err
	}
	return queueItem{
		Task: t.ID, Ref: ref, URL: pr.URL, Title: pr.Title, Author: pr.Author, Linked: linked,
		Lines: pr.Lines(), Files: pr.ChangedFiles, CI: pr.Checks.State(), Round: in.Round.Number,
		CreatedAt: pr.CreatedAt, Assessment: review.Assess(in), head: pr.HeadRef,
	}, nil, nil
}

func (a app) prShow(ctx context.Context, args []string) error {
	fs := flags("pr show")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	id := fs.Int64("task", 0, "id de la tarea")
	fresh := fs.Bool("refresh", false, "volver a leer el PR en GitHub")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "task"); err != nil {
		return err
	}
	c, err := loadReviewConfig(*cfgPath)
	if err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	t, sp, err := prTask(ctx, s, *id)
	if err != nil {
		return err
	}
	if *fresh {
		gh, _ := a.ghClient(c)
		if sp, err = refresh(ctx, c, s, gh, t); err != nil {
			return err
		}
	}
	in, err := prInput(ctx, c, s, t, sp)
	if err != nil {
		return err
	}
	actions, err := s.PRActions(ctx, t.ID)
	if err != nil {
		return err
	}
	gates, err := s.GateStatus(ctx, t.ID)
	if err != nil {
		return err
	}
	plan, err := s.Plan(ctx, t.ID, sp.PR.HeadSHA)
	if err != nil {
		return err
	}
	sp.PR.Body = "" // largo y ya lo leen los revisores con gh
	out := map[string]any{
		"task": t, "pr": sp.PR, "linkedIssue": sp.Linked, "syncedAt": sp.SyncedAt, "mode": reviewMode(c),
		"round": in.Round, "assessment": review.Assess(in), "actions": actions, "gates": gates, "costUsd": in.CostUSD,
	}
	if len(plan) > 0 {
		out["parts"] = plan
	}
	return a.print(out)
}

// prParts reparte un PR grande en partes que un revisor puede leer enteras.
// Cada parte la revisan dos familias de proveedor, así que el costo se
// multiplica: el reparto lo aprueba el humano (compuerta plan) antes de
// guardarse.
func (a app) prParts(ctx context.Context, args []string) error {
	fs := flags("pr parts")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	id := fs.Int64("task", 0, "id de la tarea")
	lines := fs.Int("lines", 0, "líneas cambiadas por parte, como mucho (por defecto review.part_lines)")
	dryRun := fs.Bool("dry-run", false, "mostrar el reparto sin proponerlo")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "task"); err != nil {
		return err
	}
	if *lines < 0 {
		return fmt.Errorf("%w: -lines no puede ser negativo", errUsage)
	}
	c, err := loadReviewConfig(*cfgPath)
	if err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	if err := notShadow(ctx, s, *id); err != nil {
		return err
	}
	t, _, err := prTask(ctx, s, *id)
	if err != nil {
		return err
	}
	gh, _ := a.ghClient(c)
	sp, err := refresh(ctx, c, s, gh, t)
	if err != nil {
		return err
	}
	pr := sp.PR
	if pr.State != "OPEN" {
		return fmt.Errorf("%s ya no está abierto en GitHub", t.Ref)
	}
	in, err := prInput(ctx, c, s, t, sp)
	if err != nil {
		return err
	}
	if plan, err := s.Plan(ctx, t.ID, pr.HeadSHA); err != nil {
		return err
	} else if len(plan) > 0 {
		return a.print(map[string]any{"planned": true, "headSha": pr.HeadSHA, "parts": plan, "missing": in.Round.Missing,
			"next": partsNext(t.ID, in.Round.Missing)})
	}
	if !pr.FilesComplete {
		return fmt.Errorf("GitHub no devolvió la lista completa de archivos de %s: no se puede repartir sin dejar archivos fuera; pide al autor que lo divida", t.Ref)
	}
	if n, err := s.AssignmentsOn(ctx, t.ID, pr.HeadSHA); err != nil {
		return err
	} else if n > 0 {
		return fmt.Errorf("el commit %s de %s ya tiene %d encargo(s) de revisión del PR entero: el reparto se decide antes de delegar", short(pr.HeadSHA), t.Ref, n)
	}
	size := *lines
	if size == 0 {
		size = c.Review.PartSize()
	}
	parts := review.Split(pr.FileLines, size)
	if len(parts) < 2 {
		return fmt.Errorf("%s cabe en una sola parte de %d líneas: delega la revisión del PR entero", t.Ref, size)
	}
	proposal := review.PartsProposal(pr, parts, size)
	if *dryRun {
		return a.print(map[string]any{"planned": false, "dryRun": true, "parts": parts, "assignments": 2 * len(parts), "proposal": proposal})
	}
	d, err := s.LatestGate(ctx, t.ID, gate.Plan)
	if err != nil {
		return err
	}
	switch {
	case d.Status == "approved" && d.Proposal == proposal:
		if err := s.SavePlan(ctx, t.ID, pr.HeadSHA, parts); err != nil {
			return err
		}
		if in, err = prInput(ctx, c, s, t, sp); err != nil {
			return err
		}
		return a.print(map[string]any{"planned": true, "headSha": pr.HeadSHA, "parts": parts, "missing": in.Round.Missing,
			"next": partsNext(t.ID, in.Round.Missing)})
	case d.Status == "rejected" && d.Proposal == proposal:
		if err := a.print(map[string]any{"planned": false, "rejected": true,
			"next": "el humano no quiso revisarlo por partes: pide al autor que lo divida con sq pr post -message"}); err != nil {
			return err
		}
		return errReported
	case d.Status == "pending" && d.Proposal == proposal:
		// Ya está propuesto; no se duplica.
	default:
		if d.ProposalID, err = s.ProposeGate(ctx, t.ID, gate.Plan, proposal); err != nil {
			return err
		}
	}
	return a.print(map[string]any{
		"planned": false, "needs": gate.Plan, "parts": parts, "assignments": 2 * len(parts), "proposal": proposal, "proposalId": d.ProposalID,
		"next": fmt.Sprintf("muestra la propuesta al humano, registra su respuesta con sq gate approve|reject -task %d -gate plan -proposal %d y vuelve a correr sq pr parts", t.ID, d.ProposalID),
	})
}

func partsNext(taskID int64, missing []string) string {
	if len(missing) == 0 {
		return "todas las partes tienen su revisión cruzada: sigue con sq pr show"
	}
	return fmt.Sprintf("delega cada parte a dos familias con sq delegate -role team-pr-reviewer -task %d -part N; faltan: %s",
		taskID, strings.Join(missing, ", "))
}

// reviewBrief es la parte del encargo que fija qué revisar: el revisor lee
// el diff de ese commit, no el del PR, que puede cambiar mientras trabaja.
func reviewBrief(a store.Assignment, pr github.PR, files []string) string {
	if len(files) == 0 {
		return fmt.Sprintf(`## Encargo de revisión %d

- PR: %s (%s)
- Commit a revisar: %s
- Rama base: %s

Lee el diff de ese commit, no el del PR (el autor puede empujar mientras revisas):

    gh api -H "Accept: application/vnd.github.diff" repos/%s/compare/%s...%s

Tu veredicto se registra con sq pr verdict -assignment %d.
`, a.ID, pr.Ref(), pr.URL, a.HeadSHA, pr.BaseRef, pr.Repo, pr.BaseRef, a.HeadSHA, a.ID)
	}
	// Un PR grande se revisa por partes: este encargo cubre solo sus
	// archivos. El filtro va con la lista como JSON, así una ruta con
	// espacios o comillas no rompe el comando.
	list, _ := json.Marshal(files)
	filter := `.[] | select(.filename as $f | any(` + string(list) + `[]; . == $f)) | "### " + .filename + " (" + .status + ")\n" + (.patch // "(GitHub no trae el diff de este archivo: es binario o muy grande; léelo completo)") + "\n"`
	filter = strings.ReplaceAll(filter, `'`, `'\''`)
	var b strings.Builder
	fmt.Fprintf(&b, `## Encargo de revisión %d · parte %d de %d

- PR: %s (%s)
- Commit a revisar: %s
- Rama base: %s

Este PR es grande y se revisa por partes. Tu encargo son solo estos %d archivos;
el resto lo revisan otros agentes. Si un hallazgo depende de un archivo de otra
parte, léelo para entender, pero reporta solo sobre los tuyos:

`, a.ID, a.Part, a.Parts, pr.Ref(), pr.URL, a.HeadSHA, pr.BaseRef, len(files))
	for _, f := range files {
		fmt.Fprintf(&b, "- `%s`\n", f)
	}
	fmt.Fprintf(&b, `
Antes de empezar confirma que el PR sigue en ese commit (si no, responde con
status blocked: el autor empujó y este encargo ya no sirve):

    gh pr view %d -R %s --json headRefOid --jq .headRefOid

El diff de tus archivos:

    gh api --paginate repos/%s/pulls/%d/files --jq '%s'

Un archivo completo en ese commit:

    gh api -H "Accept: application/vnd.github.raw" "repos/%s/contents/<ruta>?ref=%s"

Tu veredicto vale solo para esta parte y se registra con sq pr verdict -assignment %d.
`, pr.Number, pr.Repo, pr.Repo, pr.Number, filter, pr.Repo, a.HeadSHA, a.ID)
	return b.String()
}

func (a app) prVerdict(ctx context.Context, args []string) error {
	fs := flags("pr verdict")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	assignment := fs.Int64("assignment", 0, "encargo de revisión que devolvió sq delegate")
	role := fs.String("role", "team-pr-reviewer", "rol que revisó")
	input := fs.String("input", "-", "respuesta del revisor; - = stdin")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "assignment"); err != nil {
		return err
	}
	c, err := loadReviewConfig(*cfgPath)
	if err != nil {
		return err
	}
	r, _, err := c.Role(*role)
	if err != nil {
		return err
	}
	if r.Kind != "review" {
		return fmt.Errorf("%w: el rol %q no es de revisión", errUsage, *role)
	}
	text, err := readInput(a.stdin, *input)
	if err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	asg, err := s.Assignment(ctx, *assignment)
	if err != nil {
		return err
	}
	t, sp, err := prTask(ctx, s, asg.TaskID)
	if err != nil {
		return err
	}
	shadow, isShadow, err := s.Shadow(ctx, t.ID)
	if err != nil {
		return err
	}
	switch {
	case sp.PR.State != "OPEN" && !isShadow:
		return fmt.Errorf("%s ya no está abierto en GitHub", t.Ref)
	case asg.Used:
		return fmt.Errorf("el encargo de revisión %d ya tiene veredicto: delega uno nuevo", asg.ID)
	case asg.HeadSHA != sp.PR.HeadSHA:
		// Resultado tardío: se revisó un commit que ya no es el del PR.
		return fmt.Errorf("el encargo %d revisó el commit %s y el PR va en %s: delega una revisión nueva",
			asg.ID, short(asg.HeadSHA), short(sp.PR.HeadSHA))
	}
	roleExists := func(name string) bool { _, ok := c.Roles[name]; return ok }
	res, err := result.Parse(string(text), r.Kind, roleExists)
	if err != nil {
		if perr := a.print(map[string]any{"valid": false, "errors": strings.Split(err.Error(), "\n")}); perr != nil {
			return perr
		}
		return errReported
	}
	if res.Status != "ok" {
		if _, err := s.RecordStep(ctx, store.Step{TaskID: t.ID, Role: *role, Provider: asg.Provider, Model: asg.Model,
			Status: "failed", Summary: res.Status + ": " + res.Summary}); err != nil {
			return err
		}
		if perr := a.print(map[string]any{"valid": true, "recorded": false,
			"reason": fmt.Sprintf("el revisor terminó con status %q: no cuenta como veredicto", res.Status),
			"result": res}); perr != nil {
			return perr
		}
		return errReported
	}
	verdicts, err := s.Verdicts(ctx, t.ID)
	if err != nil {
		return err
	}
	round := review.RoundFor(verdicts, asg.HeadSHA)
	v, err := s.RecordVerdict(ctx, asg.ID, review.Verdict{
		Round: round.Number, HeadSHA: asg.HeadSHA, Provider: asg.Provider, Family: asg.Family, Model: asg.Model,
		Verdict: res.Verdict, Summary: res.Summary, Findings: res.Findings, Part: asg.Part, Parts: asg.Parts,
	})
	if err != nil {
		return err
	}
	if _, err := s.RecordStep(ctx, store.Step{TaskID: t.ID, Role: *role, Provider: asg.Provider, Model: asg.Model,
		Status: "ok", Summary: res.Verdict + ": " + res.Summary}); err != nil {
		return err
	}
	if _, err := moveVia(ctx, s, t, "revisión cruzada en curso", task.Reviewing); err != nil {
		return err
	}
	in, err := prInput(ctx, c, s, t, sp)
	if err != nil {
		return err
	}
	if isShadow {
		cmp := compareShadow(t, sp, shadow, in.Round)
		if cmp.Outcome != shadowPending {
			if _, err := moveVia(ctx, s, t, "sombra: "+cmp.Outcome, task.Closed); err != nil {
				return err
			}
		}
		return a.print(map[string]any{"recorded": true, "verdict": v, "round": in.Round, "shadow": cmp})
	}
	return a.print(map[string]any{"recorded": true, "verdict": v, "round": in.Round, "assessment": review.Assess(in)})
}

// awaitPublish exige que el humano haya aprobado exactamente el texto que se
// va a publicar. Si no, lo propone (una sola vez) y devuelve false.
// again es el comando que lo publica una vez aprobado.
func (a app) awaitPublish(ctx context.Context, s *store.Store, dbPath string, t store.Task, text string, why []string, again string) (bool, error) {
	d, err := s.LatestGate(ctx, t.ID, gate.Publish)
	if err != nil {
		return false, err
	}
	switch {
	case d.Status == "approved" && d.Proposal == text:
		return true, nil
	case d.Status == "rejected" && d.Proposal == text:
		if err := a.print(map[string]any{"posted": false, "rejected": true,
			"next": "el humano rechazó este texto: corrige con los revisores o descártalo"}); err != nil {
			return false, err
		}
		return false, errReported
	case d.Status == "pending" && d.Proposal == text:
		// Ya está propuesto; no se duplica.
	default:
		if d.ProposalID, err = s.ProposeGate(ctx, t.ID, gate.Publish, text); err != nil {
			return false, err
		}
	}
	draft, err := writeDraft(dbPath, t.Ref, text)
	if err != nil {
		return false, err
	}
	return false, a.print(map[string]any{
		"posted": false, "needs": gate.Publish, "why": why, "draftPath": draft, "proposal": text, "proposalId": d.ProposalID,
		"next": fmt.Sprintf("muestra la propuesta al humano, registra su respuesta con sq gate approve|reject -task %d -gate publish -proposal %d y vuelve a correr %s", t.ID, d.ProposalID, again),
	})
}

// writeDraft deja el borrador en la carpeta reviews junto a la base
// (~/.squadron/reviews por defecto) para leerlo con calma.
func writeDraft(dbPath, ref, text string) (string, error) {
	home := filepath.Dir(dbPath)
	if dbPath == "" {
		var err error
		if home, err = config.Home(); err != nil {
			return "", err
		}
	}
	dir := filepath.Join(home, "reviews")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	p := filepath.Join(dir, sanitize(ref)+".md")
	return p, os.WriteFile(p, []byte(text), 0o600)
}

func (a app) prPost(ctx context.Context, args []string) error {
	fs := flags("pr post")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	id := fs.Int64("task", 0, "id de la tarea")
	message := fs.String("message", "", "comentario libre en vez de la revisión (p. ej. pedir que se divida); - = stdin")
	dryRun := fs.Bool("dry-run", false, "mostrar lo que se publicaría sin publicar")
	force := fs.Bool("force", false, "publicar aunque un intento anterior sobre este commit quedó sin confirmar (después de mirar el PR)")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "task"); err != nil {
		return err
	}
	c, err := loadReviewConfig(*cfgPath)
	if err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	if err := notShadow(ctx, s, *id); err != nil {
		return err
	}
	t, _, err := prTask(ctx, s, *id)
	if err != nil {
		return err
	}
	gh, identity := a.ghClient(c)
	sp, err := refresh(ctx, c, s, gh, t)
	if err != nil {
		return err
	}
	pr := sp.PR
	in, err := prInput(ctx, c, s, t, sp)
	if err != nil {
		return err
	}

	if *message != "" {
		if pr.State != "OPEN" {
			return fmt.Errorf("%s ya no está abierto en GitHub", t.Ref)
		}
		text, err := readInput(a.stdin, *message)
		if err != nil {
			return err
		}
		// El commit va en el texto: aprobar este comentario no autoriza
		// repetirlo sobre otro commit.
		body := fmt.Sprintf("🤖 **Revisión automatizada (SquadronAI)** · commit %s\n\n%s\n", short(pr.HeadSHA), strings.TrimSpace(string(text)))
		// Un comentario libre no pasa por la revisión cruzada: lo decide
		// siempre el humano, también en modo publish.
		if ok, err := a.awaitPublish(ctx, s, *dbPath, t, body, []string{"un comentario libre siempre lo aprueba el humano"}, "sq pr post"); !ok {
			return err
		}
		rev := github.Review{CommitID: pr.HeadSHA, Body: body, Event: "COMMENT"}
		if *dryRun {
			return a.print(map[string]any{"posted": false, "dryRun": true, "review": rev})
		}
		// El mismo comentario no se publica dos veces sobre el mismo commit,
		// aunque su aprobación siga vigente.
		sum := sha256.Sum256([]byte(body))
		digest := "sha256:" + hex.EncodeToString(sum[:8])
		all, err := s.PRActions(ctx, t.ID)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(all, func(x store.PRAction) bool {
			return x.Action == store.ActionCommented && x.HeadSHA == pr.HeadSHA && x.Detail == digest
		}) {
			return fmt.Errorf("ese comentario ya se publicó sobre el commit %s", short(pr.HeadSHA))
		}
		if err := a.publish(ctx, s, gh, t, pr, in.Round.Number, rev, body, *force); err != nil && !errors.Is(err, github.ErrInlineRejected) {
			return err
		}
		if err := s.AddPRAction(ctx, store.PRAction{TaskID: t.ID, Round: in.Round.Number, Action: store.ActionCommented,
			Human: true, HeadSHA: pr.HeadSHA, Detail: digest}); err != nil {
			return err
		}
		return a.print(map[string]any{"posted": true, "event": rev.Event, "identity": identity, "url": pr.URL})
	}

	r := in.Round
	if blockers := review.Preconditions(pr); len(blockers) > 0 {
		if err := a.print(map[string]any{"posted": false, "blockers": blockers}); err != nil {
			return err
		}
		return errReported
	}
	switch {
	case in.Spoke:
		return fmt.Errorf("ya se publicó una revisión sobre el commit %s; falta que el autor suba cambios", short(pr.HeadSHA))
	case r.Decision == review.Pending:
		return fmt.Errorf("falta la revisión cruzada del commit %s: hacen falta veredictos de dos proveedores (hay %v)",
			short(pr.HeadSHA), r.Providers())
	case r.Decision == review.Approve:
		return fmt.Errorf("los dos revisores aprueban: usa sq pr merge")
	}
	rev, fallback := review.Compose(r, pr.HeadSHA, c.Review.CommentLimit())
	var why []string
	if c.Review.Calibrating() {
		why = append(why, "modo calibración: cada revisión la aprueba el humano antes de publicarse")
	}
	if r.Decision == review.Disagree {
		why = append(why, "los revisores no coinciden")
	}
	human := len(why) > 0
	if human {
		if ok, err := a.awaitPublish(ctx, s, *dbPath, t, fallback, why, "sq pr post"); !ok {
			return err
		}
		// Se publica exactamente lo que el humano aprobó: el texto completo,
		// sin comentarios por línea que no vio.
		rev = github.Review{CommitID: pr.HeadSHA, Body: fallback, Event: rev.Event}
	}
	if *dryRun {
		return a.print(map[string]any{"posted": false, "dryRun": true, "review": rev})
	}
	err = a.publish(ctx, s, gh, t, pr, r.Number, rev, fallback, *force)
	inlineRejected := errors.Is(err, github.ErrInlineRejected)
	if err != nil && !inlineRejected {
		return err
	}
	if err := s.AddPRAction(ctx, store.PRAction{TaskID: t.ID, Round: r.Number, Action: store.ActionPosted,
		Human: human, HeadSHA: pr.HeadSHA, Detail: rev.Event}); err != nil {
		return err
	}
	if _, err := moveVia(ctx, s, t, "cambios pedidos en la ronda "+fmt.Sprint(r.Number), task.Reviewing, task.ChangesRequested); err != nil {
		return err
	}
	return a.print(map[string]any{
		"posted": true, "event": rev.Event, "round": r.Number, "inlineComments": len(rev.Comments),
		"inlineRejected": inlineRejected, "identity": identity, "url": pr.URL,
	})
}

// publish publica una revisión dejando constancia del intento. Si un intento
// anterior sobre el mismo commit quedó sin desenlace (el proceso murió o la
// red falló después de enviar), no se sabe si GitHub la guardó: publicar otra
// a ciegas la duplicaría, así que se niega hasta que alguien mire el PR y
// repita con -force.
func (a app) publish(ctx context.Context, s *store.Store, gh *github.Client, t store.Task, pr github.PR, round int, rev github.Review, fallback string, force bool) error {
	last, found, err := s.LastAction(ctx, t.ID, pr.HeadSHA,
		store.ActionPostRequested, store.ActionPostFailed, store.ActionPosted, store.ActionCommented)
	if err != nil {
		return err
	}
	if found && last.Action == store.ActionPostRequested && !force {
		return fmt.Errorf("un intento anterior de publicar sobre el commit %s no confirmó si GitHub guardó la revisión: mira %s; si no está, repite con -force; si ya está, no publiques de nuevo",
			short(pr.HeadSHA), pr.URL)
	}
	if err := s.AddPRAction(ctx, store.PRAction{TaskID: t.ID, Round: round, Action: store.ActionPostRequested,
		HeadSHA: pr.HeadSHA, Detail: rev.Event}); err != nil {
		return err
	}
	err = gh.PostReview(ctx, pr.Repo, pr.Number, rev, fallback)
	// Un 4xx es un rechazo explícito: la revisión no existe y se puede
	// reintentar. Cualquier otro error deja el intento sin confirmar.
	if err != nil && !errors.Is(err, github.ErrInlineRejected) && strings.Contains(err.Error(), "HTTP 4") {
		if ferr := s.AddPRAction(ctx, store.PRAction{TaskID: t.ID, Round: round, Action: store.ActionPostFailed,
			HeadSHA: pr.HeadSHA, Detail: firstLine(err.Error())}); ferr != nil {
			return ferr
		}
	}
	return err
}

func short(sha string) string { return sha[:min(len(sha), 7)] }

func (a app) prMerge(ctx context.Context, args []string) error {
	fs := flags("pr merge")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	id := fs.Int64("task", 0, "id de la tarea")
	dryRun := fs.Bool("dry-run", false, "verificar sin aprobar ni mergear")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "task"); err != nil {
		return err
	}
	c, err := loadReviewConfig(*cfgPath)
	if err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	if err := notShadow(ctx, s, *id); err != nil {
		return err
	}
	t, _, err := prTask(ctx, s, *id)
	if err != nil {
		return err
	}
	gh, identity := a.ghClient(c)
	sp, err := refresh(ctx, c, s, gh, t)
	if err != nil {
		return err
	}
	pr := sp.PR
	in, err := prInput(ctx, c, s, t, sp)
	if err != nil {
		return err
	}
	blockers, human := review.MergeCheck(in)
	// Sin cuenta de servicio, la aprobación en GitHub sale con la cuenta del
	// humano y cuenta para la protección de la rama como si él hubiera
	// revisado. Eso solo con su autorización, aunque el nivel no la exija.
	if identity != "bot" && len(human) == 0 {
		human = append(human, "sin cuenta de servicio (review.bot_token_env), la aprobación en GitHub saldría a tu nombre")
	}
	if len(blockers) > 0 {
		if err := a.print(map[string]any{"merged": false, "blockers": blockers}); err != nil {
			return err
		}
		return errReported
	}
	approvedByHuman := false
	if len(human) > 0 {
		// El humano aprueba un briefing que nombra el commit y los
		// veredictos: si algo de eso cambió, el texto cambia y la aprobación
		// anterior no sirve.
		proposal := review.Briefing(in, human, "¿Lo mergeo? Responde con tus palabras; quedan registradas.")
		d, err := s.LatestGate(ctx, t.ID, gate.Merge)
		if err != nil {
			return err
		}
		switch {
		case d.Status == "approved" && d.Proposal == proposal:
			approvedByHuman = true
		case d.Status == "rejected" && d.Proposal == proposal:
			if err := a.print(map[string]any{"merged": false, "rejected": true, "why": human,
				"next": "el humano no autorizó el merge: pregúntale qué falta"}); err != nil {
				return err
			}
			return errReported
		case *dryRun:
			return a.print(map[string]any{"merged": false, "dryRun": true, "needs": gate.Merge, "why": human,
				"proposal": proposal, "identity": identity})
		default:
			if d.Status != "pending" || d.Proposal != proposal {
				if d.ProposalID, err = s.ProposeGate(ctx, t.ID, gate.Merge, proposal); err != nil {
					return err
				}
			}
			return a.print(map[string]any{"merged": false, "needs": gate.Merge, "why": human, "proposal": proposal,
				"proposalId": d.ProposalID,
				"next":       fmt.Sprintf("muestra la propuesta al humano, registra su respuesta con sq gate approve|reject -task %d -gate merge -proposal %d y vuelve a correr sq pr merge", t.ID, d.ProposalID)})
		}
	}
	subject := fmt.Sprintf("%s (#%d)", pr.Title, pr.Number)
	approval := review.ApproveBody(in.Round)
	if *dryRun {
		return a.print(map[string]any{"merged": false, "dryRun": true, "subject": subject, "approval": approval,
			"approvedByHuman": approvedByHuman, "identity": identity})
	}
	// Se registra la intención antes de tocar GitHub: si un sync ve el PR
	// mergeado antes de que esto termine, sabe que fue la squad.
	if err := s.AddPRAction(ctx, store.PRAction{TaskID: t.ID, Round: in.Round.Number, Action: store.ActionMergeRequested,
		Human: approvedByHuman, HeadSHA: pr.HeadSHA, Detail: subject}); err != nil {
		return err
	}
	// Un reintento (el merge falló después de aprobar) no deja otra
	// aprobación en el PR.
	if _, approved, err := s.LastAction(ctx, t.ID, pr.HeadSHA, store.ActionApproved); err != nil {
		return err
	} else if !approved {
		if err := gh.Approve(ctx, pr.Repo, pr.Number, pr.HeadSHA, approval); err != nil {
			return err
		}
		if err := s.AddPRAction(ctx, store.PRAction{TaskID: t.ID, Round: in.Round.Number, Action: store.ActionApproved,
			Human: approvedByHuman, HeadSHA: pr.HeadSHA}); err != nil {
			return err
		}
	}
	if err := gh.Merge(ctx, pr.Repo, pr.Number, pr.HeadSHA, subject); err != nil {
		return err
	}
	// gh puede terminar bien dejando el PR en la merge queue o con
	// auto-merge: solo cuenta como mergeado cuando GitHub lo confirma.
	after, err := gh.PullRequest(ctx, pr.Repo, pr.Number)
	if err != nil {
		return err
	}
	if after.State != "MERGED" {
		return a.print(map[string]any{"merged": false, "queued": true, "subject": subject, "url": pr.URL,
			"next": "GitHub dejó el PR en cola o con auto-merge; sq pr sync cerrará la tarea cuando GitHub confirme el merge"})
	}
	if err := s.SavePR(ctx, t.ID, after, sp.Linked); err != nil {
		return err
	}
	if err := finishMerge(ctx, c, s, t, after, approvedByHuman); err != nil {
		return err
	}
	return a.print(map[string]any{"merged": true, "subject": subject, "approvedByHuman": approvedByHuman, "identity": identity, "url": pr.URL})
}

func (a app) prMetrics(ctx context.Context, args []string) error {
	fs := flags("pr metrics")
	fs.String("config", "", "ruta de squadron.yaml (no se usa; se acepta por consistencia)")
	dbPath := fs.String("db", "", "ruta de la base")
	since := fs.Duration("since", 30*24*time.Hour, "PRs que la squad vio en este lapso")
	if err := parse(fs, args); err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	tasks, err := s.PRTasksSince(ctx, time.Now().Add(-*since))
	if err != nil {
		return err
	}
	type reviewerStats struct {
		Verdicts  int `json:"verdicts"`
		Approvals int `json:"approvals"`
	}
	var out struct {
		PRs           int                       `json:"prs"`
		Reviewed      int                       `json:"reviewed"`
		ChangesAsked  int                       `json:"changesRequested"`
		Merged        int                       `json:"merged"`
		MergedAlone   int                       `json:"mergedWithoutHuman"`
		WithoutYouPct float64                   `json:"mergedWithoutHumanPct"`
		ClosedOutside int                       `json:"closedOutsideSquad"`
		WaitingOnYou  int                       `json:"waitingOnHuman"`
		AvgRounds     float64                   `json:"avgRounds"`
		MedianHours   float64                   `json:"medianHoursToFirstAnswer"`
		ByReviewer    map[string]*reviewerStats `json:"byReviewer"`
	}
	out.ByReviewer = map[string]*reviewerStats{}
	// Espera al humano toda tarea abierta con una propuesta sin responder,
	// no solo las que alguien movió al estado awaiting_human.
	pending, err := s.PendingGates(ctx)
	if err != nil {
		return err
	}
	var rounds int
	var hours []float64
	for _, t := range tasks {
		out.PRs++
		switch {
		case t.State == task.Closed:
			out.ClosedOutside++
		case t.State == task.AwaitingHuman,
			slices.ContainsFunc(pending, func(p store.PendingGate) bool { return p.Task == t.ID }):
			out.WaitingOnYou++
		}
		verdicts, err := s.Verdicts(ctx, t.ID)
		if err != nil {
			return err
		}
		if len(verdicts) > 0 {
			out.Reviewed++
			maxRound := 0
			for _, v := range verdicts {
				maxRound = max(maxRound, v.Round)
				st := out.ByReviewer[v.Reviewer()]
				if st == nil {
					st = &reviewerStats{}
					out.ByReviewer[v.Reviewer()] = st
				}
				st.Verdicts++
				if v.Verdict == review.Approve {
					st.Approvals++
				}
			}
			rounds += maxRound
		}
		actions, err := s.PRActions(ctx, t.ID)
		if err != nil {
			return err
		}
		if len(actions) > 0 {
			hours = append(hours, actions[0].CreatedAt.Sub(t.CreatedAt).Hours())
		}
		posted := false
		for _, act := range actions {
			switch act.Action {
			case store.ActionPosted:
				posted = true
			case store.ActionMerged:
				out.Merged++
				if !act.Human {
					out.MergedAlone++
				}
			}
		}
		if posted {
			out.ChangesAsked++
		}
	}
	if out.Reviewed > 0 {
		out.AvgRounds = float64(rounds) / float64(out.Reviewed)
	}
	if out.Merged > 0 {
		out.WithoutYouPct = 100 * float64(out.MergedAlone) / float64(out.Merged)
	}
	if len(hours) > 0 {
		slices.Sort(hours)
		out.MedianHours = hours[len(hours)/2]
	}
	return a.print(out)
}

// taskSpend es lo que lleva gastado una tarea.
type taskSpend struct {
	CostUSD  float64  // pasos declarados más el consumo de los modelos con precio
	Tokens   int64    // tokens nuevos de todos sus agentes (entrada sin caché más salida)
	Unpriced []string // modelos sin precio en pricing: no suman a CostUSD
	Grants   int      // ampliaciones de presupuesto que aprobó el humano
}

// spend suma lo que lleva gastado la tarea según la base. Para incluir lo que
// los agentes gastaron desde el último sq usage scan, llama antes a
// refreshUsage.
func spend(ctx context.Context, c *config.Config, s *store.Store, t store.Task) (taskSpend, error) {
	var out taskSpend
	var err error
	if out.CostUSD, err = s.TaskCost(ctx, t.ID); err != nil {
		return out, err
	}
	if out.Grants, err = s.Approvals(ctx, t.ID, gate.Budget); err != nil {
		return out, err
	}
	rows, err := s.Usage(ctx, t.Ref)
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		out.Tokens += r.InputTokens + r.OutputTokens
		cost, ok := c.Cost(r.Model, r.InputTokens, r.CachedTokens, r.OutputTokens)
		if !ok {
			if !slices.Contains(out.Unpriced, r.Model) {
				out.Unpriced = append(out.Unpriced, r.Model)
			}
			continue
		}
		out.CostUSD += cost
	}
	slices.SortFunc(out.Unpriced, cmp.Compare)
	return out, nil
}
