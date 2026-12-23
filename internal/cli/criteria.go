package cli

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/BryanSuarez/squadron-ai/internal/result"
	"github.com/BryanSuarez/squadron-ai/internal/store"
	"github.com/BryanSuarez/squadron-ai/internal/task"
)

// Una tarea está bien hecha si cumple sus criterios de aceptación, todos. sq
// guarda la lista, exige que otro proveedor compruebe cada uno y no deja
// cerrar la tarea si queda alguno sin comprobar.

const maxCriteria = 30

var bulletRe = regexp.MustCompile(`^(?:[-*•]|\d+[.)])\s*(?:\[[ xX]\]\s*)?`)

func (a app) criteriaSet(ctx context.Context, args []string) error {
	fs := flags("criteria set")
	fs.String("config", "", "ruta de squadron.yaml (no se usa; se acepta por consistencia)")
	dbPath := fs.String("db", "", "ruta de la base")
	id := fs.Int64("task", 0, "id de la tarea")
	file := fs.String("file", "-", "un criterio por línea; - = stdin")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "task"); err != nil {
		return err
	}
	text, err := readInput(a.stdin, *file)
	if err != nil {
		return err
	}
	var list []string
	for line := range strings.SplitSeq(string(text), "\n") {
		line = strings.TrimSpace(bulletRe.ReplaceAllString(strings.TrimSpace(line), ""))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if utf8.RuneCountInString(line) > 300 {
			return fmt.Errorf("un criterio se comprueba con un sí o un no: este es demasiado largo, sepáralo: %.60s…", line)
		}
		list = append(list, line)
	}
	if len(list) == 0 || len(list) > maxCriteria {
		return fmt.Errorf("hay %d criterios: se espera entre 1 y %d, uno por línea", len(list), maxCriteria)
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
		return fmt.Errorf("%s es la revisión de un PR, no una tarea de Linear", t.Ref)
	}
	if err := s.SetCriteria(ctx, t.ID, list); err != nil {
		return err
	}
	return a.printCriteria(ctx, s, t)
}

func (a app) criteriaShow(ctx context.Context, args []string) error {
	fs := flags("criteria show")
	fs.String("config", "", "ruta de squadron.yaml (no se usa; se acepta por consistencia)")
	dbPath := fs.String("db", "", "ruta de la base")
	id := fs.Int64("task", 0, "id de la tarea")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := required(fs, "task"); err != nil {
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
	return a.printCriteria(ctx, s, t)
}

// checked es un criterio con lo que dijo el otro proveedor.
type checked struct {
	store.Criterion
	State    string `json:"state"` // cumplido | no_cumplido | sin_comprobar
	Evidence string `json:"evidence,omitempty"`
}

const (
	criterionMet     = "cumplido"
	criterionUnmet   = "no_cumplido"
	criterionPending = "sin_comprobar"
)

func (a app) printCriteria(ctx context.Context, s *store.Store, t store.Task) error {
	list, err := criteriaOf(ctx, s, t)
	if err != nil {
		return err
	}
	met := 0
	for _, c := range list {
		if c.State == criterionMet {
			met++
		}
	}
	return a.print(map[string]any{"criteria": list, "met": met, "total": len(list)})
}

// criteriaOf cruza los criterios con las revisiones vigentes de esta ronda.
func criteriaOf(ctx context.Context, s *store.Store, t store.Task) ([]checked, error) {
	list, err := s.Criteria(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	reviews, err := currentReviews(ctx, s, t)
	if err != nil {
		return nil, err
	}
	out := []checked{}
	for _, c := range list {
		x := checked{Criterion: c, State: criterionPending}
		// Una tarea de varios repos tiene una revisión por PR: basta que una
		// lo compruebe, pero si otra dice que no se cumple, no se cumple.
		for _, r := range reviews {
			for _, got := range r.Criteria {
				if got.N != c.N || x.State == criterionUnmet {
					continue
				}
				x.State, x.Evidence = criterionMet, got.Evidence
				if !got.Met {
					x.State = criterionUnmet
				}
			}
		}
		out = append(out, x)
	}
	return out, nil
}

// checkCriteria exige que el revisor responda por los criterios con evidencia
// y que no apruebe si alguno no se cumple.
func checkCriteria(criteria []store.Criterion, r *result.Result) error {
	if len(criteria) == 0 {
		return errors.New("la tarea no tiene criterios de aceptación: regístralos con sq criteria set y pásaselos al revisor")
	}
	var errs []error
	if len(r.Criteria) == 0 {
		errs = append(errs, errors.New(`falta criteria: por cada criterio comprobado, {"n": número, "met": true o false, "evidence": cómo se comprobó}`))
	}
	for _, c := range r.Criteria {
		if !slices.ContainsFunc(criteria, func(x store.Criterion) bool { return x.N == c.N }) {
			errs = append(errs, fmt.Errorf("criteria: la tarea no tiene el criterio %d", c.N))
		}
		if strings.TrimSpace(c.Evidence) == "" {
			errs = append(errs, fmt.Errorf("criteria %d: falta evidence, cómo se comprobó", c.N))
		}
		if !c.Met && r.Verdict == "approve" {
			errs = append(errs, fmt.Errorf("verdict approve con el criterio %d sin cumplir", c.N))
		}
	}
	return errors.Join(errs...)
}

// criteriaBlockers dice qué criterios impiden dar la tarea por terminada.
func criteriaBlockers(list []checked) []string {
	if len(list) == 0 {
		return []string{"la tarea no tiene criterios de aceptación registrados: sq criteria set"}
	}
	var out []string
	for _, c := range list {
		switch c.State {
		case criterionPending:
			out = append(out, fmt.Sprintf("criterio %d sin comprobar por el otro proveedor: %s", c.N, c.Text))
		case criterionUnmet:
			out = append(out, fmt.Sprintf("criterio %d no se cumple: %s (%s)", c.N, c.Text, c.Evidence))
		}
	}
	return out
}
