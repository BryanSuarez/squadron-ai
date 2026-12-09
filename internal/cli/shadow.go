package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/BryanSuarez/squadron-ai/internal/github"
	"github.com/BryanSuarez/squadron-ai/internal/review"
	"github.com/BryanSuarez/squadron-ai/internal/store"
	"github.com/BryanSuarez/squadron-ai/internal/task"
)

// Modo sombra: la squad revisa un PR que ya se cerró y que un humano revisó,
// sin publicar nada, y sq compara los dos veredictos. Sirve para saber
// cuánto coincide la squad con el tech lead antes de darle más autonomía, sin
// arriesgar un PR real.

// shadowNote va al principio del encargo de una revisión en sombra.
const shadowNote = `## Revisión en sombra

Este PR ya está cerrado. Revísalo como si acabara de llegar: tu veredicto se compara con el que dio una persona.
No leas las revisiones ni los comentarios que ya tiene el PR (no uses gh pr view --comments ni la API de reviews): solo el diff, la descripción y la tarea.
`

const (
	shadowPending  = "pending"        // faltan veredictos de la squad
	shadowAgree    = "agree"          // la squad decidió lo mismo que el humano
	shadowStricter = "squad_stricter" // el humano aprobó y la squad pide cambios
	shadowLooser   = "squad_looser"   // el humano pidió cambios y la squad aprueba
	shadowSplit    = "split"          // los dos revisores no coincidieron entre sí
)

type shadowResult struct {
	Task    int64  `json:"task"`
	Ref     string `json:"ref"`
	Human   string `json:"human,omitempty"` // se calla hasta que la squad termina
	Squad   string `json:"squad"`
	Outcome string `json:"outcome"`
	// StaleHuman: el humano revisó un commit anterior al que quedó en el PR;
	// la squad revisa el último, así que la comparación es aproximada.
	StaleHuman bool     `json:"staleHuman,omitempty"`
	Blockers   []string `json:"blockers,omitempty"` // lo que la squad habría bloqueado
	Next       string   `json:"next,omitempty"`
}

func compareShadow(t store.Task, sp store.StoredPR, sh store.Shadow, round review.Round) shadowResult {
	out := shadowResult{Task: t.ID, Ref: t.Ref, Human: sh.Human, Squad: round.Decision,
		StaleHuman: sh.HumanSHA != "" && sh.HumanSHA != sp.PR.HeadSHA}
	switch {
	case round.Decision == review.Pending:
		out.Outcome = shadowPending
		out.Next = fmt.Sprintf("faltan revisores: sq delegate -role team-pr-reviewer -task %d -catalog F", t.ID)
	case round.Decision == review.Disagree:
		out.Outcome = shadowSplit
	case round.Decision == sh.Human:
		out.Outcome = shadowAgree
	case round.Decision == review.RequestChanges:
		out.Outcome = shadowStricter
	default:
		out.Outcome = shadowLooser
	}
	if out.Outcome == shadowStricter || out.Outcome == shadowSplit {
		for _, v := range round.Verdicts {
			for _, f := range v.Findings {
				if f.Severity == "blocker" || f.Severity == "major" {
					where := ""
					if f.File != "" {
						where = " (" + f.File + ")"
					}
					out.Blockers = append(out.Blockers, fmt.Sprintf("%s: %s%s", v.Provider, f.Message, where))
				}
			}
		}
	}
	return out
}

// notShadow impide que una revisión en sombra llegue a GitHub.
func notShadow(ctx context.Context, s *store.Store, taskID int64) error {
	_, shadow, err := s.Shadow(ctx, taskID)
	if err != nil {
		return err
	}
	if shadow {
		return fmt.Errorf("%w: la tarea %d es una revisión en sombra: no se publica, no se mergea ni se reparte; su resultado está en sq pr shadow", errUsage, taskID)
	}
	return nil
}

// humanVerdict es el último veredicto que una persona dejó en el PR. No
// cuentan los comentarios, las revisiones descartadas, las del autor ni las
// que publicó la squad con la cuenta del humano.
func humanVerdict(reviews []github.HumanReview, author, reviewer string) (github.HumanReview, bool) {
	for _, r := range slices.Backward(reviews) {
		switch {
		case r.State != "APPROVED" && r.State != "CHANGES_REQUESTED":
		case review.FromSquad(r.Body), strings.HasSuffix(r.Login, "[bot]"), strings.EqualFold(r.Login, author):
		case reviewer != "" && !strings.EqualFold(r.Login, reviewer):
		default:
			return r, true
		}
	}
	return github.HumanReview{}, false
}

func (a app) prShadow(ctx context.Context, args []string) error {
	fs := flags("pr shadow")
	cfgPath := fs.String("config", "", "ruta de squadron.yaml")
	dbPath := fs.String("db", "", "ruta de la base")
	ref := fs.String("ref", "", "PR ya cerrado a revisar en sombra (owner/repo#N); sin -ref muestra el resultado de todas")
	reviewer := fs.String("reviewer", "", "comparar con la revisión de este usuario de GitHub; vacío = review.tech_lead o, si no hay, la última de cualquier persona")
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
	if *ref == "" {
		return a.shadowReport(ctx, c.Review.TechLead, s)
	}
	repo, n, err := github.ParseRef(*ref)
	if err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	if !c.Review.InScope(repo) {
		return fmt.Errorf("%w: %s está fuera de review.orgs y review.repos", errUsage, repo)
	}
	gh, _ := a.ghClient(c)
	pr, err := gh.PullRequest(ctx, repo, n)
	if err != nil {
		return err
	}
	if pr.State == "OPEN" {
		return fmt.Errorf("%w: %s sigue abierto: la sombra es para PRs ya cerrados; uno abierto se revisa de verdad con sq pr sync", errUsage, *ref)
	}
	if max := c.Policy.MaxChangedLines; max > 0 && pr.Lines() > max {
		return fmt.Errorf("%w: %s cambia %d líneas (tope %d): la sombra no reparte en partes; elige un PR más chico", errUsage, *ref, pr.Lines(), max)
	}
	if *reviewer == "" {
		*reviewer = c.Review.TechLead
	}
	reviews, err := gh.Reviews(ctx, repo, n)
	if err != nil {
		return err
	}
	hv, ok := humanVerdict(reviews, pr.Author, *reviewer)
	if !ok {
		who := "ninguna persona"
		if *reviewer != "" {
			who = *reviewer + " no"
		}
		return fmt.Errorf("%s aprobó ni pidió cambios en %s: no hay con qué comparar", who, *ref)
	}
	t, created, err := s.AddTask(ctx, task.KindPRReview, *ref, pr.Title, repo)
	if err != nil {
		return err
	}
	if _, already, err := s.Shadow(ctx, t.ID); err != nil {
		return err
	} else if !created && !already {
		return fmt.Errorf("%w: la squad ya revisó %s de verdad (tarea %d): no se puede repetir en sombra", errUsage, *ref, t.ID)
	}
	if t.Type == "" {
		if _, ok := c.TaskTypes[reviewType]; ok {
			if t, err = s.ClassifyTask(ctx, t.ID, reviewType, "revisión en sombra"); err != nil {
				return err
			}
		}
	}
	linked := review.FindIssue(c.Review.IssueKeys, pr.Title, pr.HeadRef, pr.Body)
	if err := s.SavePR(ctx, t.ID, pr, linked); err != nil {
		return err
	}
	human := review.Approve
	if hv.State == "CHANGES_REQUESTED" {
		human = review.RequestChanges
	}
	sh := store.Shadow{TaskID: t.ID, Human: human, HumanSHA: hv.SHA, ReviewedAt: hv.At}
	if err := s.SaveShadow(ctx, sh); err != nil {
		return err
	}
	in, err := prInput(ctx, c, s, t, store.StoredPR{PR: pr, Linked: linked})
	if err != nil {
		return err
	}
	// El veredicto del humano no se imprime aquí: el hilo que delega no
	// debe pasárselo a los revisores. Se ve al final, en el resultado.
	cmp := compareShadow(t, store.StoredPR{PR: pr}, sh, in.Round)
	cmp.Human = ""
	if cmp.Outcome != shadowPending {
		cmp.Human = sh.Human
	}
	return a.print(map[string]any{"task": t, "shadow": cmp, "comparedWith": hv.Login, "lines": pr.Lines()})
}

func (a app) shadowReport(ctx context.Context, techLead string, s *store.Store) error {
	shadows, err := s.Shadows(ctx)
	if err != nil {
		return err
	}
	results := []shadowResult{}
	counts := map[string]int{}
	for _, sh := range shadows {
		t, sp, err := prTask(ctx, s, sh.TaskID)
		if err != nil {
			return err
		}
		verdicts, err := s.Verdicts(ctx, t.ID)
		if err != nil {
			return err
		}
		cmp := compareShadow(t, sp, sh, review.RoundFor(verdicts, sp.PR.HeadSHA))
		if cmp.Outcome == shadowPending {
			cmp.Human = "" // todavía no: quien delega no debe saberlo
		}
		counts[cmp.Outcome]++
		results = append(results, cmp)
	}
	compared := len(results) - counts[shadowPending]
	out := map[string]any{
		"compared": compared, "pending": counts[shadowPending],
		"agree": counts[shadowAgree], "squadStricter": counts[shadowStricter],
		"squadLooser": counts[shadowLooser], "split": counts[shadowSplit],
		"reviews": results,
	}
	if compared > 0 {
		out["agreement"] = float64(counts[shadowAgree]) / float64(compared)
	}
	switch {
	case compared == 0:
		out["reading"] = "todavía no hay sombras terminadas: sq pr shadow -ref owner/repo#N y delega los dos revisores"
	case counts[shadowLooser] > 0:
		out["reading"] = "la squad aprobó PRs en los que el humano pidió cambios: revisa esos casos antes de subir la autonomía y guarda lo que faltó con sq lessons add"
	case compared < 10:
		out["reading"] = fmt.Sprintf("van %d comparadas: junta al menos 10 antes de decidir sobre la autonomía", compared)
	default:
		out["reading"] = "donde la squad fue más estricta, mira blockers: o encontró algo real o es una falsa alarma que conviene anotar con sq lessons add"
	}
	return a.print(out)
}
