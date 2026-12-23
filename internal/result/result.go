// Package result valida lo que devuelve cada agente de la squad.
//
// Cada agente termina su respuesta con un bloque ```json que sigue el
// contrato de su tipo de rol. El tech lead no avanza con texto libre: si el
// bloque falta o no cumple, se lo devuelve al agente con los errores.
package result

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

type Result struct {
	Status    string   `json:"status"` // ok | blocked | failed
	Summary   string   `json:"summary"`
	Evidence  []string `json:"evidence,omitempty"`  // comandos corridos y su resultado
	Risks     []string `json:"risks,omitempty"`     // lo que podría salir mal
	Questions []string `json:"questions,omitempty"` // lo que solo el humano puede decidir

	// implementation y test
	Changes []Change `json:"changes,omitempty"`
	Branch  string   `json:"branch,omitempty"`

	// design
	Plan *Plan `json:"plan,omitempty"`

	// review del trabajo propio: qué criterios de aceptación comprobó
	Criteria []Criterion `json:"criteria,omitempty"`

	// review
	Verdict  string    `json:"verdict,omitempty"` // approve | request_changes
	Findings []Finding `json:"findings,omitempty"`
}

type Change struct {
	File    string `json:"file"`
	Summary string `json:"summary"`
}

type Plan struct {
	Size     string    `json:"size"` // S | M | L | XL
	Subtasks []Subtask `json:"subtasks"`
}

type Subtask struct {
	ID        string   `json:"id"`
	Role      string   `json:"role"`
	Title     string   `json:"title"`
	DependsOn []string `json:"dependsOn,omitempty"`
}

// Criterion es la comprobación de un criterio de aceptación de la tarea.
type Criterion struct {
	N        int    `json:"n"` // su número en la lista de la tarea
	Met      bool   `json:"met"`
	Evidence string `json:"evidence"` // cómo se comprobó
}

type Finding struct {
	Severity string `json:"severity"` // blocker | major | minor | nit
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	Message  string `json:"message"`
}

var (
	statuses   = []string{"ok", "blocked", "failed"}
	sizes      = []string{"S", "M", "L", "XL"}
	verdicts   = []string{"approve", "request_changes"}
	severities = []string{"blocker", "major", "minor", "nit"}
)

// ErrNoBlock indica que la respuesta no trae el bloque JSON del contrato.
var ErrNoBlock = errors.New("la respuesta no termina con un bloque ```json")

var fence = regexp.MustCompile("(?s)```json\\s*\\n(.*?)\\n\\s*```")

// ErrAmbiguous indica que la respuesta trae más de un bloque de resultado.
var ErrAmbiguous = errors.New("la respuesta trae más de un bloque ```json con status: deja solo el resultado final, y cita cualquier otro JSON sin el campo status o fuera de un bloque json")

// Extract devuelve el último bloque ```json del texto. Si el texto completo
// ya es un objeto JSON, lo acepta tal cual. Si hay más de un bloque que
// parece un resultado (un objeto con status), lo rechaza: el contenido que
// un agente cita (el cuerpo de un PR, la respuesta de otro agente) no puede
// hacerse pasar por su veredicto.
func Extract(text string) ([]byte, error) {
	if m := fence.FindAllStringSubmatch(text, -1); len(m) > 0 {
		results := 0
		for _, b := range m {
			var probe struct {
				Status *string `json:"status"`
			}
			if json.Unmarshal([]byte(b[1]), &probe) == nil && probe.Status != nil {
				results++
			}
		}
		if results > 1 {
			return nil, ErrAmbiguous
		}
		return []byte(m[len(m)-1][1]), nil
	}
	if t := strings.TrimSpace(text); strings.HasPrefix(t, "{") && json.Valid([]byte(t)) {
		return []byte(t), nil
	}
	return nil, ErrNoBlock
}

// Parse extrae y valida el resultado de un agente cuyo rol es de tipo kind.
// roleExists valida los roles que un plan asigna a sus subtareas.
func Parse(text, kind string, roleExists func(string) bool) (*Result, error) {
	raw, err := Extract(text)
	if err != nil {
		return nil, err
	}
	var r Result
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("el bloque JSON no es válido: %w", err)
	}
	if done, ok := synonyms[strings.ToLower(strings.TrimSpace(r.Status))]; ok {
		r.Status = done
	}
	if err := r.Validate(kind, roleExists); err != nil {
		return nil, err
	}
	return &r, nil
}

// synonyms son otras formas de decir que terminó. Devolverle la respuesta a un
// agente por esta palabra cuesta minutos y no mejora nada: el veredicto y los
// hallazgos se validan igual.
var synonyms = map[string]string{"completed": "ok", "complete": "ok", "done": "ok", "success": "ok", "finished": "ok"}

// Validate reporta todos los incumplimientos juntos, para que el agente los
// corrija en una sola vuelta.
func (r *Result) Validate(kind string, roleExists func(string) bool) error {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if !slices.Contains(statuses, r.Status) {
		fail("status %q: se espera uno de %v", r.Status, statuses)
	}
	if strings.TrimSpace(r.Summary) == "" {
		fail("summary vacío")
	}
	if r.Status == "blocked" && len(r.Questions) == 0 && len(r.Risks) == 0 {
		fail("status blocked: explica el bloqueo en questions o risks")
	}
	if r.Status != "ok" {
		return errors.Join(errs...) // lo específico del rol solo se exige si terminó
	}

	switch kind {
	case "implementation", "test":
		if len(r.Changes) == 0 {
			fail("changes vacío: lista cada archivo tocado")
		}
		if len(r.Evidence) == 0 {
			fail("evidence vacío: incluye los comandos de prueba que corriste y su resultado")
		}
	case "design":
		if r.Plan == nil {
			fail("falta plan")
		} else if _, err := r.Plan.Waves(roleExists); err != nil {
			errs = append(errs, err)
		}
	case "review":
		if !slices.Contains(verdicts, r.Verdict) {
			fail("verdict %q: se espera uno de %v", r.Verdict, verdicts)
		}
		for i, f := range r.Findings {
			if !slices.Contains(severities, f.Severity) {
				fail("findings[%d].severity %q: se espera uno de %v", i, f.Severity, severities)
			}
			if strings.TrimSpace(f.Message) == "" {
				fail("findings[%d].message vacío", i)
			}
		}
		if r.Verdict == "approve" && r.HasBlockers() {
			fail("verdict approve con hallazgos blocker: o se corrigen o se pide cambios")
		}
		// Lo importante se corrige antes del merge: aprobar con un major
		// lo mergearía sin corregir.
		if r.Verdict == "approve" && slices.ContainsFunc(r.Findings, func(f Finding) bool { return f.Severity == "major" }) {
			fail("verdict approve con hallazgos major: un major se corrige antes del merge; pide cambios o bájalo a minor si es una sugerencia")
		}
	}
	return errors.Join(errs...)
}

// HasBlockers indica si la revisión encontró algo que impide mergear.
func (r *Result) HasBlockers() bool {
	return slices.ContainsFunc(r.Findings, func(f Finding) bool { return f.Severity == "blocker" })
}

// Waves ordena las subtareas en oleadas: las de una misma oleada no dependen
// entre sí y pueden delegarse en paralelo. Falla si hay ids repetidos, roles
// inexistentes, dependencias desconocidas o ciclos.
func (p *Plan) Waves(roleExists func(string) bool) ([][]string, error) {
	var errs []error
	if !slices.Contains(sizes, strings.ToUpper(p.Size)) {
		errs = append(errs, fmt.Errorf("plan.size %q: se espera uno de %v", p.Size, sizes))
	}
	if len(p.Subtasks) == 0 {
		errs = append(errs, errors.New("plan.subtasks vacío"))
	}
	byID := make(map[string]Subtask, len(p.Subtasks))
	for _, s := range p.Subtasks {
		if s.ID == "" {
			errs = append(errs, fmt.Errorf("subtarea %q sin id", s.Title))
			continue
		}
		if _, dup := byID[s.ID]; dup {
			errs = append(errs, fmt.Errorf("subtarea %q repetida", s.ID))
		}
		byID[s.ID] = s
		if roleExists != nil && !roleExists(s.Role) {
			errs = append(errs, fmt.Errorf("subtarea %q: el rol %q no existe en la squad", s.ID, s.Role))
		}
	}
	for _, s := range p.Subtasks {
		for _, d := range s.DependsOn {
			if _, ok := byID[d]; !ok {
				errs = append(errs, fmt.Errorf("subtarea %q depende de %q, que no existe", s.ID, d))
			}
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	// Kahn: en cada vuelta salen las subtareas cuyas dependencias ya salieron.
	done := map[string]bool{}
	var waves [][]string
	for len(done) < len(byID) {
		var wave []string
		for _, s := range p.Subtasks {
			if !done[s.ID] && !slices.ContainsFunc(s.DependsOn, func(d string) bool { return !done[d] }) {
				wave = append(wave, s.ID)
			}
		}
		if len(wave) == 0 {
			var stuck []string
			for _, s := range p.Subtasks {
				if !done[s.ID] {
					stuck = append(stuck, s.ID)
				}
			}
			return nil, fmt.Errorf("el plan tiene un ciclo de dependencias entre %v", stuck)
		}
		for _, id := range wave {
			done[id] = true
		}
		waves = append(waves, wave)
	}
	return waves, nil
}
