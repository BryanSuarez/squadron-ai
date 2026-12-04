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
)

// transitions es la única fuente de verdad del flujo. Desde awaiting_human
// el humano puede reencauzar la tarea a cualquier etapa activa.
var transitions = map[State][]State{
	Queued:           {Analyzing, Reviewing, Failed},
	Analyzing:        {Planning, AwaitingHuman, Failed},
	Planning:         {Implementing, AwaitingHuman, Failed},
	AwaitingHuman:    {Analyzing, Planning, Implementing, Reviewing, Deploying, Done, Failed},
	Implementing:     {QA, AwaitingHuman, Failed},
	QA:               {Implementing, Reviewing, AwaitingHuman, Failed},
	Reviewing:        {Implementing, ChangesRequested, PROpen, Done, AwaitingHuman, Failed},
	ChangesRequested: {Reviewing, AwaitingHuman, Failed},
	PROpen:           {Reviewing, Deploying, Done, AwaitingHuman, Failed},
	Deploying:        {Done, AwaitingHuman, Failed},
}

// ParseState acepta solo estados conocidos.
func ParseState(s string) (State, error) {
	st := State(s)
	if _, ok := transitions[st]; ok || st == Done || st == Failed {
		return st, nil
	}
	return "", fmt.Errorf("estado %q desconocido", s)
}

// Closed indica que la tarea ya no avanza.
func (s State) Closed() bool { return s == Done || s == Failed }

// CanTransition valida un cambio de estado.
func CanTransition(from, to State) error {
	if slices.Contains(transitions[from], to) {
		return nil
	}
	return fmt.Errorf("no se puede pasar de %s a %s; desde %s se puede ir a %v", from, to, from, transitions[from])
}
