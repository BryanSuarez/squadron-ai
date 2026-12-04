package cli

import (
	"cmp"
	"context"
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
// humano o con checks en rojo.

const reviewType = "review"

// ghClient arma el cliente de GitHub. Si review.bot_token_env apunta a una
// variable con token, las revisiones salen de esa cuenta de servicio.
func (a app) ghClient(c *config.Config) (*github.Client, string) {
	if name := c.Review.BotTokenEnv; name != "" {
		if tok := os.Getenv(name); tok != "" {
			return github.New(a.gh, []string{"GH_TOKEN=" + tok}), "bot"
		}
	}
	return github.New(a.gh, nil), "humano"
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
	posted, err := s.PostedRound(ctx, t.ID)
	if err != nil {
		return review.Input{}, err
	}
	cost, _, err := spend(ctx, c, s, t)
	if err != nil {
		return review.Input{}, err
	}
	return review.Input{
		PR:          sp.PR,
		Linked:      sp.Linked,
		Round:       review.RoundFor(verdicts, sp.PR.HeadSHA),
		PostedRound: posted,
		CostUSD:     cost,
		Policy:      c.Policy,
		Review:      c.Review,
		MergeGate:   slices.Contains(gate.ForType(c, t.Kind, t.Type), gate.Merge),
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

// refresh vuelve a leer el PR en GitHub y guarda la foto.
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
	return s.PullRequest(ctx, t.ID)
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
	c, err := loadConfig(*cfgPath)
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
		By    string `json:"mergedBy,omitempty"`
	}
	// Listas vacías como [] y no null: los agentes leen el JSON tal cual.
	queue, closed, failures := []queueItem{}, []closedPR{}, []failure{}
	for _, ref := range refs {
		item, gone, err := a.syncOne(ctx, c, s, gh, ref)
		switch {
		case err != nil:
			failures = append(failures, failure{ref, err.Error()})
		case gone != nil:
			closed = append(closed, closedPR{gone.ID, gone.Ref, item.Next, item.Author})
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
	return a.print(map[string]any{
		"mode":     reviewMode(c),
		"identity": identity,
		"queue":    queue,
		"closed":   closed,
		"errors":   failures,
	})
}

// syncOne sincroniza un PR. Si ya no está abierto, cierra la tarea y la
// devuelve en gone.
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
		if !t.State.Closed() {
			note := "cerrado en GitHub"
			if pr.State == "MERGED" {
				note = "mergeado en GitHub por " + pr.MergedBy
			}
			if t, err = s.MoveTask(ctx, t.ID, task.Closed, note); err != nil {
				return queueItem{}, nil, err
			}
		}
		return queueItem{Author: pr.MergedBy, Assessment: review.Assessment{Next: pr.State}}, &t, nil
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
	c, err := loadConfig(*cfgPath)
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
	sp.PR.Body = "" // largo y ya lo leen los revisores con gh
	return a.print(map[string]any{
		"task": t, "pr": sp.PR, "linkedIssue": sp.Linked, "syncedAt": sp.SyncedAt, "mode": reviewMode(c),
		"round": in.Round, "assessment": review.Assess(in), "actions": actions, "gates": gates, "costUsd": in.CostUSD,
	})
}

func (a app) prVerdict(ctx context.Context, args []string) error {
	fs := flags("pr verdict")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	id := fs.Int64("task", 0, "id de la tarea")
	role := fs.String("role", "team-pr-reviewer", "rol que revisó")
	provider := fs.String("provider", "", "proveedor del revisor (claudeAgent, codex…)")
	model := fs.String("model", "", "modelo del revisor")
	input := fs.String("input", "-", "respuesta del revisor; - = stdin")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "task", "provider", "model"); err != nil {
		return err
	}
	c, err := loadConfig(*cfgPath)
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
	t, sp, err := prTask(ctx, s, *id)
	if err != nil {
		return err
	}
	if sp.PR.State != "OPEN" {
		return fmt.Errorf("%s ya no está abierto en GitHub", t.Ref)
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
		if _, err := s.RecordStep(ctx, store.Step{TaskID: t.ID, Role: *role, Provider: *provider, Model: *model,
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
	round := review.RoundFor(verdicts, sp.PR.HeadSHA)
	v, err := s.AddVerdict(ctx, t.ID, review.Verdict{
		Round: round.Number, HeadSHA: sp.PR.HeadSHA, Provider: *provider, Model: *model,
		Verdict: res.Verdict, Summary: res.Summary, Findings: res.Findings,
	})
	if err != nil {
		return err
	}
	if _, err := s.RecordStep(ctx, store.Step{TaskID: t.ID, Role: *role, Provider: *provider, Model: *model,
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
	return a.print(map[string]any{"recorded": true, "verdict": v, "round": in.Round, "assessment": review.Assess(in)})
}

// awaitPublish exige que el humano haya aprobado exactamente el texto que se
// va a publicar. Si no, lo propone (una sola vez) y devuelve false.
func (a app) awaitPublish(ctx context.Context, s *store.Store, dbPath string, t store.Task, text string, why []string) (bool, error) {
	d, err := s.LatestGate(ctx, t.ID, gate.Publish)
	if err != nil {
		return false, err
	}
	switch {
	case d.Status == "approved" && d.Proposal == text:
		return true, nil
	case d.Status == "rejected" && d.Proposal == text:
		if err := a.print(map[string]any{"posted": false, "rejected": true,
			"next": "el humano rechazó este texto: corrige con los revisores (sq pr verdict) o descártalo"}); err != nil {
			return false, err
		}
		return false, errReported
	case d.Status == "pending" && d.Proposal == text:
		// Ya está propuesto; no se duplica.
	default:
		if err := s.ProposeGate(ctx, t.ID, gate.Publish, text); err != nil {
			return false, err
		}
	}
	draft, err := writeDraft(dbPath, t.Ref, text)
	if err != nil {
		return false, err
	}
	return false, a.print(map[string]any{
		"posted": false, "needs": gate.Publish, "why": why, "draftPath": draft, "proposal": text,
		"next": "muestra la propuesta al humano, registra su respuesta con sq gate approve|reject -gate publish y vuelve a correr sq pr post",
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
	t, sp, err := prTask(ctx, s, *id)
	if err != nil {
		return err
	}
	gh, identity := a.ghClient(c)
	// Se publica sobre el commit revisado: si el autor subió algo, la
	// revisión quedó vieja.
	reviewed := sp.PR.HeadSHA
	if sp, err = refresh(ctx, c, s, gh, t); err != nil {
		return err
	}
	if sp.PR.State != "OPEN" {
		return fmt.Errorf("%s ya no está abierto en GitHub", t.Ref)
	}
	in, err := prInput(ctx, c, s, t, sp)
	if err != nil {
		return err
	}
	repo, n := sp.PR.Repo, sp.PR.Number

	if *message != "" {
		text, err := readInput(a.stdin, *message)
		if err != nil {
			return err
		}
		body := "🤖 **Revisión automatizada (SquadronAI)**\n\n" + strings.TrimSpace(string(text)) + "\n"
		// Un comentario libre lo decide siempre el humano.
		if ok, err := a.awaitPublish(ctx, s, *dbPath, t, body, []string{"un comentario libre siempre lo aprueba el humano"}); !ok {
			return err
		}
		rev := github.Review{CommitID: sp.PR.HeadSHA, Body: body, Event: "COMMENT"}
		if *dryRun {
			return a.print(map[string]any{"posted": false, "dryRun": true, "review": rev})
		}
		if err := gh.PostReview(ctx, repo, n, rev, body); err != nil {
			return err
		}
		if err := s.AddPRAction(ctx, store.PRAction{TaskID: t.ID, Round: in.Round.Number, Action: store.ActionCommented, Human: true}); err != nil {
			return err
		}
		return a.print(map[string]any{"posted": true, "event": rev.Event, "identity": identity, "url": sp.PR.URL})
	}

	r := in.Round
	switch {
	case sp.PR.HeadSHA != reviewed:
		return fmt.Errorf("el autor subió commits nuevos (%s → %s): la ronda %d quedó vieja; revisa de nuevo",
			short(reviewed), short(sp.PR.HeadSHA), r.Number-1)
	case r.Number <= in.PostedRound:
		return fmt.Errorf("la ronda %d ya se publicó; falta que el autor suba cambios", r.Number)
	case r.Decision == review.Pending:
		return fmt.Errorf("falta la revisión cruzada: hacen falta veredictos de dos proveedores (hay %v)", r.Providers())
	case r.Decision == review.Approve:
		return fmt.Errorf("los dos revisores aprueban: usa sq pr merge")
	}
	rev, fallback := review.Compose(r, sp.PR.HeadSHA, c.Review.CommentLimit())
	var why []string
	if c.Review.Calibrating() {
		why = append(why, "modo calibración: cada revisión la aprueba el humano antes de publicarse")
	}
	if r.Decision == review.Disagree {
		why = append(why, "los revisores no coinciden")
	}
	human := len(why) > 0
	if human {
		if ok, err := a.awaitPublish(ctx, s, *dbPath, t, fallback, why); !ok {
			return err
		}
	}
	if *dryRun {
		return a.print(map[string]any{"posted": false, "dryRun": true, "review": rev})
	}
	err = gh.PostReview(ctx, repo, n, rev, fallback)
	inlineRejected := errors.Is(err, github.ErrInlineRejected)
	if err != nil && !inlineRejected {
		return err
	}
	if err := s.AddPRAction(ctx, store.PRAction{TaskID: t.ID, Round: r.Number, Action: store.ActionPosted,
		Human: human, Detail: rev.Event}); err != nil {
		return err
	}
	if _, err := moveVia(ctx, s, t, "cambios pedidos en la ronda "+fmt.Sprint(r.Number), task.Reviewing, task.ChangesRequested); err != nil {
		return err
	}
	return a.print(map[string]any{
		"posted": true, "event": rev.Event, "round": r.Number, "inlineComments": len(rev.Comments),
		"inlineRejected": inlineRejected, "identity": identity, "url": sp.PR.URL,
	})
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
	c, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	s, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	t, _, err := prTask(ctx, s, *id)
	if err != nil {
		return err
	}
	gh, _ := a.ghClient(c)
	// Se decide con lo que hay en GitHub ahora, no con la foto del sync.
	sp, err := refresh(ctx, c, s, gh, t)
	if err != nil {
		return err
	}
	in, err := prInput(ctx, c, s, t, sp)
	if err != nil {
		return err
	}
	blockers, human := review.MergeCheck(in)
	if len(blockers) > 0 {
		if err := a.print(map[string]any{"merged": false, "blockers": blockers}); err != nil {
			return err
		}
		return errReported
	}
	approvedByHuman := false
	if len(human) > 0 {
		d, err := s.LatestGate(ctx, t.ID, gate.Merge)
		if err != nil {
			return err
		}
		// Solo vale una decisión posterior al último veredicto: aprobar una
		// versión anterior del PR no autoriza a mergear la actual.
		fresh := !d.At.Before(in.Round.LastVerdictAt)
		switch {
		case d.Status == "approved" && fresh:
			approvedByHuman = true
		case d.Status == "rejected" && fresh:
			if err := a.print(map[string]any{"merged": false, "rejected": true, "why": human,
				"next": "el humano no autorizó el merge: pregúntale qué falta"}); err != nil {
				return err
			}
			return errReported
		default:
			proposal := review.Briefing(in, human, "¿Lo mergeo? Responde con tus palabras; quedan registradas.")
			if d.Status != "pending" || !fresh {
				if err := s.ProposeGate(ctx, t.ID, gate.Merge, proposal); err != nil {
					return err
				}
			}
			return a.print(map[string]any{"merged": false, "needs": gate.Merge, "why": human, "proposal": proposal,
				"next": "muestra la propuesta al humano, registra su respuesta con sq gate approve|reject -gate merge y vuelve a correr sq pr merge"})
		}
	}
	subject := fmt.Sprintf("%s (#%d)", sp.PR.Title, sp.PR.Number)
	approval := review.ApproveBody(in.Round)
	if *dryRun {
		return a.print(map[string]any{"merged": false, "dryRun": true, "subject": subject, "approval": approval,
			"approvedByHuman": approvedByHuman})
	}
	if err := gh.Approve(ctx, sp.PR.Repo, sp.PR.Number, approval); err != nil {
		return err
	}
	if err := gh.Merge(ctx, sp.PR.Repo, sp.PR.Number, sp.PR.HeadSHA, subject); err != nil {
		return err
	}
	if err := s.AddPRAction(ctx, store.PRAction{TaskID: t.ID, Round: in.Round.Number, Action: store.ActionMerged,
		Human: approvedByHuman, Detail: subject}); err != nil {
		return err
	}
	t, err = moveVia(ctx, s, t, "aprobado por la revisión cruzada", task.Reviewing)
	if err != nil {
		return err
	}
	st, err := s.GateStatus(ctx, t.ID)
	if err != nil {
		return err
	}
	if err := gate.CheckMove(c, t.Kind, t.Type, task.Done, st); err != nil {
		return fmt.Errorf("mergeado en GitHub, pero la tarea no pudo cerrarse: %w", err)
	}
	if _, err := s.MoveTask(ctx, t.ID, task.Done, "squash and merge: "+subject); err != nil {
		return err
	}
	return a.print(map[string]any{"merged": true, "subject": subject, "approvedByHuman": approvedByHuman, "url": sp.PR.URL})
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
	var rounds int
	var hours []float64
	for _, t := range tasks {
		out.PRs++
		switch t.State {
		case task.Closed:
			out.ClosedOutside++
		case task.AwaitingHuman:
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

// spend es lo gastado por una tarea: los pasos con costo declarado más el
// consumo leído de los registros, valorizado con pricing. unpriced lista
// los modelos sin precio, que no suman.
func spend(ctx context.Context, c *config.Config, s *store.Store, t store.Task) (float64, []string, error) {
	total, err := s.TaskCost(ctx, t.ID)
	if err != nil {
		return 0, nil, err
	}
	rows, err := s.Usage(ctx, t.Ref)
	if err != nil {
		return 0, nil, err
	}
	var unpriced []string
	for _, r := range rows {
		cost, ok := c.Cost(r.Model, r.InputTokens, r.CachedTokens, r.OutputTokens)
		if !ok {
			if !slices.Contains(unpriced, r.Model) {
				unpriced = append(unpriced, r.Model)
			}
			continue
		}
		total += cost
	}
	slices.SortFunc(unpriced, cmp.Compare)
	return total, unpriced, nil
}
