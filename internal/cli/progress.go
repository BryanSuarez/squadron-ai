package cli

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/BryanSuarez/squadron-ai/internal/config"
	"github.com/BryanSuarez/squadron-ai/internal/gate"
	"github.com/BryanSuarez/squadron-ai/internal/github"
	"github.com/BryanSuarez/squadron-ai/internal/linear"
	"github.com/BryanSuarez/squadron-ai/internal/result"
	"github.com/BryanSuarez/squadron-ai/internal/store"
	"github.com/BryanSuarez/squadron-ai/internal/task"
	"github.com/BryanSuarez/squadron-ai/internal/usage"
)

type step struct{ id, label string }

// steps son los pasos del modo continuo, en orden. Los leen personas que no
// programan: dicen qué pasa, no cómo.
var codeSteps = []step{
	{"understand", "Entender la tarea"}, {stepContrast, "Contrastar con otro modelo"}, {"build", "Construir y probar"},
	{"review", "Revisión de otro modelo"}, {"close", "Cerrar"},
}

var reportSteps = []step{
	{"understand", "Entender la tarea"}, {stepContrast, "Contrastar con otro modelo"}, {"write", "Escribir el informe"},
	{"review", "Revisión de otro modelo"}, {"close", "Cerrar"},
}

// stepWaiting y stepDone no son pasos del camino: dicen cómo quedó la tarea.
const (
	stepWaiting = "waiting"
	stepDone    = "done"
)

const (
	stepContrast = "contrast"
	// stepAsked anota que se pidió el segundo análisis: corre a la vez que lo
	// demás, así que no es el paso en que va la tarea.
	stepAsked = "contrast_asked"
	// stepTest era un paso aparte. Construir y probar es un mismo bucle, y
	// los agentes no lo anotaban: se sigue aceptando como construir.
	stepTest = "test"
)

func stepsFor(c *config.Config, t store.Task) []step {
	if gate.TypeWritesCode(c, t.Type) {
		return codeSteps
	}
	return reportSteps
}

// thisRound son los pasos desde la última vez que se tomó la tarea: si QA la
// devolvió, lo de antes ya se contó.
func thisRound(all []store.ProgressEntry) []store.ProgressEntry {
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].Step == codeSteps[0].id {
			return all[i:]
		}
	}
	return all
}

// progressComment arma el comentario vivo de la tarea.
func progressComment(steps []step, entries []store.ProgressEntry, now time.Time) string {
	entries, asked, contrasted := journey(steps, entries)
	if len(entries) == 0 {
		return ""
	}
	last := entries[len(entries)-1]
	spent := map[string]time.Duration{}
	notes := map[string]string{}
	for i, e := range entries {
		end := now
		if i+1 < len(entries) {
			end = entries[i+1].At
		}
		spent[e.Step] += end.Sub(e.At)
		if e.Note != "" {
			notes[e.Step] = e.Note
		}
	}
	var b strings.Builder
	at := slices.IndexFunc(steps, func(s step) bool { return s.id == last.Step })
	switch {
	case last.Step == stepDone:
		b.WriteString("🤖 **Avance (SquadronAI)** · terminada en " + clock(last.At.Sub(entries[0].At)))
	case last.Step == stepWaiting:
		b.WriteString("🤖 **Avance (SquadronAI)** · ⏸️ espera una respuesta de quien la tiene asignada")
	default:
		fmt.Fprintf(&b, "🤖 **Avance (SquadronAI)** · paso %d de %d", at+1, len(steps))
	}
	b.WriteString("\n\n")
	for i, s := range steps {
		took, seen := spent[s.id]
		switch {
		case s.id == last.Step:
			fmt.Fprintf(&b, "- ▶️ **%s**", s.label)
		case s.id == stepContrast && contrasted != nil:
			notes[s.id] = contrasted.Note
			fmt.Fprintf(&b, "- ✅ %s", s.label) // corrió a la vez: su tiempo no se suma
		case s.id == stepContrast && asked && last.Step != stepDone:
			fmt.Fprintf(&b, "- 🔄 %s · a la vez que lo demás", s.label)
		case s.id == steps[len(steps)-1].id && last.Step == stepDone:
			fmt.Fprintf(&b, "- ✅ %s", s.label)
		case seen:
			fmt.Fprintf(&b, "- ✅ %s · %s", s.label, clock(took))
		case at > i || last.Step == stepDone:
			fmt.Fprintf(&b, "- ➖ %s", s.label) // no hizo falta
		default:
			fmt.Fprintf(&b, "- ⬜ %s", s.label)
		}
		if n := notes[s.id]; n != "" {
			b.WriteString(" — " + n)
		}
		b.WriteString("\n")
	}
	b.WriteString("\n")
	switch last.Step {
	case stepDone:
		b.WriteString("El resumen está en otro comentario.")
	case stepWaiting:
		b.WriteString("La pregunta está en el hilo de la tarea en T3 Code.")
	default:
		fmt.Fprintf(&b, "No hace falta hacer nada. Actualizado a las %s.", now.Format("15:04"))
	}
	b.WriteString("\n")
	return b.String()
}

// journey separa el camino de la tarea del segundo análisis, que corre a la vez:
// si llega cuando ya se está construyendo, la tarea no vuelve al paso 2.
func journey(steps []step, all []store.ProgressEntry) (moves []store.ProgressEntry, asked bool, contrasted *store.ProgressEntry) {
	order := func(id string) int { return slices.IndexFunc(steps, func(s step) bool { return s.id == id }) }
	furthest := 0
	for _, e := range all {
		switch {
		case e.Step == stepAsked:
			asked = true
			continue
		case e.Step == stepTest:
			e.Step = "build"
		case e.Step == stepContrast && furthest > order(stepContrast):
			contrasted = &e
			continue
		}
		furthest = max(furthest, order(e.Step))
		moves = append(moves, e)
	}
	return moves, asked, contrasted
}

// clock escribe una duración como la diría una persona.
func clock(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "menos de 1 min"
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Round(time.Minute).Minutes()))
	default:
		return fmt.Sprintf("%d h %d min", int(d.Hours()), int(d.Minutes())%60)
	}
}

// track anota un paso y actualiza el comentario vivo en Linear. Que Linear no
// responda no frena el trabajo: devuelve el aviso y se sigue.
func track(ctx context.Context, c *config.Config, s *store.Store, t store.Task, e store.ProgressEntry) (warning string, err error) {
	if err := s.AddProgress(ctx, t.ID, e); err != nil {
		return "", err
	}
	// Con comments: ask el humano aprueba cada texto; un avance que cambia a
	// cada rato no se puede aprobar, así que queda solo en sq.
	if !c.Linear.Progress || c.Linear.AsksToComment() {
		return "", nil
	}
	all, err := s.Progress(ctx, t.ID)
	if err != nil {
		return "", err
	}
	cl, err := linearClient(c)
	if err != nil {
		return "no se publicó el avance: " + err.Error(), nil
	}
	target, err := cl.Target(ctx, t.Ref)
	if err == nil && target.Mine {
		body := progressComment(stepsFor(c, t), thisRound(all), time.Now())
		err = cl.Upsert(ctx, target.ID, linear.CommentID(target.ID, usage.Mark(t.Ref, t.CreatedAt)+" avance"), body)
	}
	if err != nil {
		return "no se publicó el avance: " + err.Error(), nil
	}
	return "", nil
}

// warn agrega un aviso a una salida, solo si lo hay.
func warn(out map[string]any, warning string) {
	if warning != "" {
		out["warning"] = warning
	}
}

func (a app) progress(ctx context.Context, args []string) error {
	fs := flags("progress")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	id := fs.Int64("task", 0, "id de la tarea")
	name := fs.String("step", "", "understand | contrast | build | write | review | close, o waiting si espera una respuesta del humano")
	note := fs.String("note", "", "una frase para quien no programa: qué se decidió o encontró")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "task", "step"); err != nil {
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
	steps := stepsFor(c, t)
	if *name == stepTest && gate.TypeWritesCode(c, t.Type) {
		*name = "build"
	}
	i := slices.IndexFunc(steps, func(s step) bool { return s.id == *name })
	if *name == stepWaiting && t.Kind == task.KindIssue {
		warning, err := track(ctx, c, s, t, store.ProgressEntry{Step: stepWaiting})
		if err != nil {
			return err
		}
		out := map[string]any{"step": stepWaiting, "next": "haz la pregunta aquí, en este hilo, y termina el turno"}
		warn(out, warning)
		return a.print(out)
	}
	if i < 0 || t.Kind != task.KindIssue {
		names := make([]string, len(steps))
		for i, s := range steps {
			names[i] = s.id
		}
		return fmt.Errorf("%w: paso %q: en %s se espera uno de %s", errUsage, *name, t.Ref, strings.Join(names, ", "))
	}
	warning, err := track(ctx, c, s, t, store.ProgressEntry{Step: *name, Note: strings.Join(strings.Fields(*note), " ")})
	if err != nil {
		return err
	}
	out := map[string]any{"step": steps[i].id, "label": steps[i].label, "position": i + 1, "of": len(steps)}
	warn(out, warning)
	return a.print(out)
}

// vendor agrupa los modelos de una misma casa: dos cuentas o dos modelos del
// mismo proveedor suelen equivocarse igual, así que no son otra opinión.
func vendor(s string) string {
	s = strings.ToLower(s)
	for _, v := range []struct{ name, words string }{{"anthropic", "claude"}, {"openai", "gpt codex openai"}, {"google", "gemini antigravity"}, {"xai", "grok"}} {
		if slices.ContainsFunc(strings.Fields(v.words), func(w string) bool { return strings.Contains(s, w) }) {
			return v.name
		}
	}
	return s
}

// authors son las casas que escribieron la tarea: quien dijo tomarla con sq
// start y el cliente desde el que corre este comando, que es quien trabaja.
// Solo si no se sabe ninguna de las dos se supone el perfil code.
func authors(ctx context.Context, c *config.Config, s *store.Store, t store.Task) ([]string, error) {
	steps, err := s.Progress(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range thisRound(steps) {
		if e.Actor != "" {
			out = append(out, vendor(e.Actor))
		}
	}
	if client := currentClient(); client != "" {
		out = append(out, client)
	}
	if len(out) == 0 && len(c.Profiles["code"]) > 0 {
		out = append(out, vendor(c.Profiles["code"][0]))
	}
	return out, nil
}

// currentClient deduce la casa del agente que corre sq, por las variables que
// su cliente deja en el entorno.
func currentClient() string {
	switch {
	case os.Getenv("CLAUDE_CODE_SESSION_ID") != "" || os.Getenv("CLAUDECODE") != "":
		return "anthropic"
	case os.Getenv("CODEX_THREAD_ID") != "" || os.Getenv("CODEX_SESSION_ID") != "":
		return "openai"
	}
	return ""
}

// reviewAdd registra el veredicto de otro proveedor sobre el trabajo propio.
// sq linear finish lo exige: que la revisión se haya hecho, y sobre el commit
// que se entrega, no depende de la palabra del agente que escribió el código.
func (a app) reviewAdd(ctx context.Context, args []string) error {
	fs := flags("review add")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	id := fs.Int64("task", 0, "id de la tarea")
	pr := fs.String("pr", "", "PR revisado: owner/repo#N; vacío = el informe")
	sha := fs.String("sha", "", "commit que leyó el revisor (obligatorio con -pr)")
	by := fs.String("by", "", "quién revisó: proveedor/modelo")
	input := fs.String("input", "-", "respuesta del revisor, con su bloque json; - = stdin")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "task", "by"); err != nil {
		return err
	}
	if *pr != "" && len(*sha) < 7 {
		return fmt.Errorf("%w: review add: con -pr indica en -sha el commit que leyó el revisor", errUsage)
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
		return fmt.Errorf("%s es la revisión de un PR del equipo: usa sq pr verdict", t.Ref)
	}
	wrote, err := authors(ctx, c, s, t)
	if err != nil {
		return err
	}
	if slices.Contains(wrote, vendor(*by)) {
		return fmt.Errorf("%s es de la misma casa que quien escribe (%s): la revisión la hace otro proveedor", *by, strings.Join(wrote, ", "))
	}
	text, err := readInput(a.stdin, *input)
	if err != nil {
		return err
	}
	r, err := result.Parse(string(text), "review", nil)
	if err != nil {
		return fmt.Errorf("la respuesta del revisor no es válida, devuélvesela con esto: %w", err)
	}
	if r.Status != "ok" {
		return fmt.Errorf("el revisor no terminó (%s): %s", r.Status, r.Summary)
	}
	criteria, err := s.Criteria(ctx, t.ID)
	if err != nil {
		return err
	}
	if err := checkCriteria(criteria, r); err != nil {
		return fmt.Errorf("la respuesta del revisor no es válida, devuélvesela con esto: %w", err)
	}
	rev := store.CrossReview{Reviewer: *by, Verdict: r.Verdict, Summary: r.Summary, Findings: r.Findings, Criteria: r.Criteria}
	if *pr != "" {
		gh, _ := a.ghClient(c)
		head, ref, err := headOf(ctx, gh, *pr)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(head, *sha) {
			return fmt.Errorf("%s ya está en el commit %s y se revisó %s: hay que revisar el nuevo", ref, short(head), short(*sha))
		}
		rev.PR, rev.SHA = ref, head
	}
	if err := s.AddCrossReview(ctx, t.ID, rev); err != nil {
		return err
	}
	all, err := s.CrossReviews(ctx, t.ID)
	if err != nil {
		return err
	}
	rounds := 0
	for _, x := range all {
		if x.PR == rev.PR {
			rounds++
		}
	}
	next := "aprobado: sigue"
	if rev.Verdict != "approve" {
		next = "corrige los hallazgos blocker y major y los criterios sin cumplir, sube el commit y pide otra revisión que lo compruebe"
		if rounds >= max(c.Policy.MaxReviewRounds, 1) {
			next = fmt.Sprintf("van %d rondas sin acuerdo: pregunta al humano en este hilo, con los dos puntos de vista", rounds)
		}
	}
	return a.print(map[string]any{"recorded": true, "review": rev, "round": rounds, "next": next, "thread": t.Thread})
}

// currentReviews son las revisiones vigentes: la última de cada PR desde que
// se tomó la tarea.
func currentReviews(ctx context.Context, s *store.Store, t store.Task) (map[string]store.CrossReview, error) {
	reviews, err := s.CrossReviews(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	steps, err := s.Progress(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	var since time.Time
	if round := thisRound(steps); len(round) > 0 {
		since = round[0].At
	}
	latest := map[string]store.CrossReview{}
	for _, r := range reviews {
		if !r.At.Before(since) {
			latest[r.PR] = r
		}
	}
	return latest, nil
}

// missingReviews dice qué falta revisar antes de cerrar en modo continuo.
func missingReviews(latest map[string]store.CrossReview, prs map[string]string) []string {
	if len(prs) == 0 {
		prs = map[string]string{"": ""}
	}
	var out []string
	for pr, head := range prs {
		what := "el informe"
		if pr != "" {
			what = pr + " en su commit " + short(head)
		}
		r, ok := latest[pr]
		switch {
		case !ok || r.SHA != head:
			out = append(out, "falta que otro proveedor revise "+what+": sq review add")
		case r.Verdict != "approve":
			out = append(out, r.Reviewer+" pidió cambios en "+what+": "+r.Summary)
		}
	}
	slices.Sort(out)
	return out
}

// headOf lee el último commit de un PR.
func headOf(ctx context.Context, gh *github.Client, ref string) (sha, name string, err error) {
	repo, number, err := github.ParseRef(ref)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", errUsage, err)
	}
	pr, err := gh.PullRequest(ctx, repo, number)
	return pr.HeadSHA, pr.Ref(), err
}
