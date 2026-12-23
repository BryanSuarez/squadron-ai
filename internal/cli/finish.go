package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/BryanSuarez/squadron-ai/internal/config"
	"github.com/BryanSuarez/squadron-ai/internal/gate"
	"github.com/BryanSuarez/squadron-ai/internal/github"
	"github.com/BryanSuarez/squadron-ai/internal/linear"
	"github.com/BryanSuarez/squadron-ai/internal/review"
	"github.com/BryanSuarez/squadron-ai/internal/store"
	"github.com/BryanSuarez/squadron-ai/internal/task"
)

// maxSummary es el largo máximo del resumen: lo leen QA y producto, no es el
// informe ni la descripción del PR.
const maxSummary = 2000

func commentsMode(l config.Linear) string {
	if l.AsksToComment() {
		return config.CommentsAsk
	}
	return config.CommentsAuto
}

// linearFinish cierra una tarea en Linear: comenta un resumen para QA y
// producto y la mueve al estado de terminada. Se niega si la entrega no está
// aprobada, si un PR no está bien o si la tarea es de otra persona.
func (a app) linearFinish(ctx context.Context, args []string) error {
	fs := flags("linear finish")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	id := fs.Int64("task", 0, "id de la tarea")
	file := fs.String("file", "-", "resumen en Markdown; - = stdin")
	prs := fs.String("pr", "", "PRs de la tarea separados por coma: owner/repo#N")
	to := fs.String("to", "", "estado de Linear; vacío = linear.finished_state")
	dryRun := fs.Bool("dry-run", false, "mostrar el comentario y el cambio de estado sin escribir en Linear")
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
	if *to == "" {
		*to = c.Linear.FinishedState
	}
	if *to == "" {
		return fmt.Errorf("%w: linear finish: indica -to o define linear.finished_state", errUsage)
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
	text, err := readInput(a.stdin, *file)
	if err != nil {
		return err
	}
	st, err := s.GateStatus(ctx, t.ID)
	if err != nil {
		return err
	}
	gh, _ := a.ghClient(c)
	var pulls []github.PR
	for _, ref := range splitList(*prs) {
		repo, number, err := github.ParseRef(ref)
		if err != nil {
			return fmt.Errorf("%w: %v", errUsage, err)
		}
		pr, err := gh.PullRequest(ctx, repo, number)
		if err != nil {
			return err
		}
		pulls = append(pulls, pr)
	}
	cl, err := linearClient(c)
	if err != nil {
		return err
	}
	state, err := target.Find(*to)
	if err != nil {
		return err
	}
	summary := strings.TrimSpace(string(text))
	criteria, err := criteriaOf(ctx, s, t)
	if err != nil {
		return err
	}
	blockers := finishBlockers(c, t, st, pulls, summary)
	if c.TaskTypes[t.Type].Autonomy >= gate.Continuous {
		// Nadie miró antes de construir: a cambio, otro proveedor tuvo que
		// aprobar exactamente lo que se entrega y comprobar cada criterio.
		missing, err := unproven(ctx, s, t, pulls, criteria)
		if err != nil {
			return err
		}
		blockers = append(blockers, missing...)
	}
	if len(blockers) > 0 {
		if err := a.print(map[string]any{"finished": false, "blockers": blockers}); err != nil {
			return err
		}
		return errReported
	}

	body := finishComment(summary, criteria, pulls)
	ahead := target.Ahead(state)
	if *dryRun {
		return a.print(map[string]any{"finished": false, "dryRun": true, "comment": body,
			"from": target.State.Name, "to": state.Name, "moves": !ahead, "url": target.URL})
	}
	if c.Linear.AsksToComment() {
		why := []string{"el comentario sale con tu cuenta de Linear y lo lee todo el equipo (linear.comments: ask)"}
		if ok, err := a.awaitPublish(ctx, s, *dbPath, t, body, why, "sq linear finish con el mismo resumen"); !ok {
			return err
		}
	}
	// Primero el comentario: si el cambio de estado falla, repetir el comando
	// encuentra el comentario ya puesto y solo mueve la tarea.
	url, created, err := cl.Comment(ctx, target.ID, body)
	if err != nil {
		return fmt.Errorf("comentar en %s: %w", t.Ref, err)
	}
	out := map[string]any{"finished": true, "commentUrl": url, "commented": created,
		"moved": false, "state": target.State.Name, "url": target.URL, "thread": t.Thread}
	if ahead {
		// QA o producto ya la movieron más adelante: devolverla la sacaría
		// de su cola.
		out["note"] = fmt.Sprintf("la tarea ya estaba en %s: no se movió a %s", target.State.Name, state.Name)
	} else {
		if err := cl.Move(ctx, target.ID, state); err != nil {
			return fmt.Errorf("el resumen quedó comentado, pero no se pudo mover %s a %s (repite el comando): %w", t.Ref, state.Name, err)
		}
		out["moved"], out["state"] = true, state.Name
	}
	// Y también queda cerrada en sq: un paso menos que recordar. Con un PR
	// abierto todavía falta que una persona lo mergee.
	next := task.Done
	if slices.ContainsFunc(pulls, func(pr github.PR) bool { return pr.State == "OPEN" }) {
		next = task.PROpen
	}
	path := []task.State{next}
	if c.TaskTypes[t.Type].Autonomy >= gate.Continuous {
		// En modo continuo un solo agente hizo todas las etapas: se recorren
		// aquí. En los demás, saltarse QA o la revisión sigue sin permitirse.
		path = []task.State{task.Planning, task.Implementing, task.QA, task.Reviewing, next}
	}
	if t, err = moveVia(ctx, s, t, "cerrada en Linear", path...); err != nil {
		return err
	}
	out["taskState"] = t.State
	// Una tarea que no se siguió paso a paso no necesita un avance al final.
	steps, err := s.Progress(ctx, t.ID)
	if err != nil {
		return err
	}
	if len(steps) > 0 {
		warning, err := track(ctx, c, s, t, store.ProgressEntry{Step: stepDone})
		if err != nil {
			return err
		}
		warn(out, warning)
	}
	return a.print(out)
}

// closedInLinear impide dar por cerrada en sq una tarea entregada que en
// Linear sigue abierta: para el equipo, lo que no se ve en Linear no está
// terminado. No depende de que el agente recuerde el último paso.
func closedInLinear(ctx context.Context, c *config.Config, t store.Task, to task.State, st gate.Status) error {
	delivered := to == task.Done || (to == task.Closed && st.Approved(gate.Delivery))
	if t.Kind != task.KindIssue || !delivered || c.Linear.FinishedState == "" {
		return nil
	}
	cl, err := linearClient(c)
	if errors.Is(err, linear.ErrNoKey) {
		return nil // esta instalación no usa Linear
	}
	if err != nil {
		return err
	}
	target, err := cl.Target(ctx, t.Ref)
	if err != nil {
		return fmt.Errorf("no se pudo comprobar en Linear si %s está cerrada: %w", t.Ref, err)
	}
	state, err := target.Find(c.Linear.FinishedState)
	if err != nil {
		return err
	}
	if !target.Mine || target.Ahead(state) {
		return nil
	}
	return fmt.Errorf("%s sigue en %s en Linear: ciérrala antes con sq linear finish -task %d, que comenta el resumen y la mueve a %s",
		t.Ref, target.State.Name, t.ID, state.Name)
}

// unproven dice qué falta que compruebe otro proveedor: su aprobación del
// último commit y cada criterio de aceptación. Un PR ya mergeado lo aprobó una
// persona, pero eso no dice que la tarea cumpla lo que pedía.
func unproven(ctx context.Context, s *store.Store, t store.Task, prs []github.PR, criteria []checked) ([]string, error) {
	open := map[string]string{}
	for _, pr := range prs {
		if pr.State == "OPEN" {
			open[pr.Ref()] = pr.HeadSHA
		}
	}
	out := criteriaBlockers(criteria)
	if len(prs) > 0 && len(open) == 0 {
		return out, nil
	}
	latest, err := currentReviews(ctx, s, t)
	if err != nil {
		return nil, err
	}
	return append(missingReviews(latest, open), out...), nil
}

// finishBlockers es lo que falta para dar una tarea por terminada.
func finishBlockers(c *config.Config, t store.Task, st gate.Status, prs []github.PR, summary string) []string {
	var out []string
	codes := gate.TypeWritesCode(c, t.Type)
	switch {
	case t.Type == "":
		out = append(out, "la tarea no está clasificada: corre sq task classify")
	case slices.Contains(gate.ForType(c, t.Kind, t.Type), gate.Delivery) && !st.Approved(gate.Delivery):
		out = append(out, "el humano no ha aprobado la entrega: propónla con sq gate propose -gate delivery")
	}
	if codes && len(prs) == 0 {
		out = append(out, "la tarea cambia código: indica sus PRs con -pr owner/repo#N")
	}
	for _, pr := range prs {
		switch pr.State {
		case "MERGED":
		case "OPEN":
			for _, b := range review.Preconditions(pr) {
				out = append(out, pr.Ref()+": "+b)
			}
		default:
			out = append(out, pr.Ref()+": se cerró sin mergear")
		}
	}
	if err := checkSummary(summary, codes); err != nil {
		out = append(out, err.Error())
	}
	return out
}

// checkSummary exige lo mínimo para que QA y producto puedan usarlo.
func checkSummary(summary string, codes bool) error {
	if summary == "" {
		return errors.New("el resumen está vacío")
	}
	if n := utf8.RuneCountInString(summary); n > maxSummary {
		return fmt.Errorf("el resumen tiene %d caracteres (tope %d): es para leer en un minuto; el detalle va en el PR", n, maxSummary)
	}
	need := []string{"Qué se hizo"}
	if codes {
		need = append(need, "Cómo probarlo", "Dónde probarlo")
	}
	lower := strings.ToLower(summary)
	var missing []string
	for _, n := range need {
		if !strings.Contains(lower, strings.ToLower(n)) {
			missing = append(missing, "«"+n+"»")
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("al resumen le falta %s: QA y producto lo necesitan para seguir", strings.Join(missing, ", "))
	}
	return nil
}

// finishComment arma el comentario. No lleva el estado de los PRs: si cambia
// entre que el humano aprueba y se publica, el texto sigue siendo el mismo.
func finishComment(summary string, criteria []checked, prs []github.PR) string {
	var b strings.Builder
	fmt.Fprintf(&b, "🤖 **Resumen de la tarea (SquadronAI)**\n\n%s\n", summary)
	if len(criteria) > 0 {
		b.WriteString("\n**Criterios de aceptación**\n")
		for _, c := range criteria {
			mark := map[string]string{criterionMet: "✅", criterionUnmet: "❌"}[c.State]
			if mark == "" {
				mark = "⬜"
			}
			fmt.Fprintf(&b, "- %s %s\n", mark, c.Text)
		}
	}
	if len(prs) > 0 {
		b.WriteString("\n**Pull requests**\n")
		for _, pr := range prs {
			fmt.Fprintf(&b, "- [%s](%s)\n", pr.Ref(), pr.URL)
		}
	}
	return b.String()
}
