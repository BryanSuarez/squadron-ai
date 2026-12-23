// Package task define el ciclo de vida de una tarea de la squad.
//
// Hay dos tipos de tarea con el mismo ciclo:
//   - issue: una tarea de Linear asignada al humano, que la squad desarrolla.
//   - pr-review: un PR de un colaborador que pidió revisión al humano.
package task

import (
	"fmt"
	"slices"
)

type Kind string

const (
	KindIssue    Kind = "issue"
	KindPRReview Kind = "pr-review"
)

func ParseKind(s string) (Kind, error) {
	switch k := Kind(s); k {
	case KindIssue, KindPRReview:
		return k, nil
	}
	return "", fmt.Errorf("tipo de tarea %q: se espera %q o %q", s, KindIssue, KindPRReview)
}

type State string

const (
	Queued           State = "queued"
	Analyzing        State = "analyzing"
	Planning         State = "planning"
	AwaitingHuman    State = "awaiting_human"
	Implementing     State = "implementing"
	QA               State = "qa"
	Reviewing        State = "reviewing"
	ChangesRequested State = "changes_requested"
	PROpen           State = "pr_open"
	Deploying        State = "deploying"
	Done             State = "done"
	Failed           State = "failed"
	// Closed: el PR se mergeó o se cerró en GitHub fuera de la squad.
	Closed State = "closed"
)

// transitions es la única fuente de verdad del flujo. Desde awaiting_human
// el humano puede reencauzar la tarea a cualquier etapa activa. Cualquier
// estado activo puede pasar a closed (el PR se cerró en GitHub) y volver a
// queued si se reabre.
var transitions = map[State][]State{
	Queued:           {Analyzing, Reviewing, AwaitingHuman, Failed, Closed},
	Analyzing:        {Planning, AwaitingHuman, Failed, Closed},
	Planning:         {Implementing, AwaitingHuman, Failed, Closed},
	AwaitingHuman:    {Analyzing, Planning, Implementing, Reviewing, Deploying, Done, Failed, Closed},
	Implementing:     {QA, AwaitingHuman, Failed, Closed},
	QA:               {Implementing, Reviewing, AwaitingHuman, Failed, Closed},
	Reviewing:        {Implementing, ChangesRequested, PROpen, Done, AwaitingHuman, Failed, Closed},
	ChangesRequested: {Reviewing, AwaitingHuman, Failed, Closed},
	PROpen:           {Reviewing, Deploying, Done, AwaitingHuman, Failed, Closed},
	Deploying:        {Done, AwaitingHuman, Failed, Closed},
	// Un PR cerrado puede reabrirse en GitHub.
	Closed: {Queued},
	// Una tarea que falló (se cayó el proveedor, se acabó el presupuesto) se
	// puede reintentar: la referencia es única, así que sin esta salida no
	// habría forma de volver a trabajarla.
	Failed: {Queued},
	// QA o producto pueden devolver una tarea entregada: es la misma tarea de
	// Linear, que vuelve a estar en curso.
	Done: {Queued},
}

// ParseState acepta solo estados conocidos.
func ParseState(s string) (State, error) {
	st := State(s)
	if _, ok := transitions[st]; ok || st.Closed() {
		return st, nil
	}
	return "", fmt.Errorf("estado %q desconocido", s)
}

// Closed indica que la tarea ya no avanza.
func (s State) Closed() bool { return s == Done || s == Failed || s == Closed }

// CanTransition valida un cambio de estado.
func CanTransition(from, to State) error {
	if slices.Contains(transitions[from], to) {
		return nil
	}
	return fmt.Errorf("no se puede pasar de %s a %s; desde %s se puede ir a %v", from, to, from, transitions[from])
}
