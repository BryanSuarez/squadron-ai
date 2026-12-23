package linear

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// State es un estado del flujo de un equipo.
type State struct {
	ID       string
	Name     string
	Type     string // backlog | unstarted | started | completed | canceled…
	Position float64
}

// Target es lo que hace falta para escribir en una tarea.
type Target struct {
	ID         string
	Identifier string
	URL        string
	Mine       bool // asignada al dueño de la key
	State      State
	States     []State // los del equipo de la tarea
}

// Target trae la tarea con los estados de su equipo.
func (c *Client) Target(ctx context.Context, identifier string) (Target, error) {
	const q = `query($id: String!) { issue(id: $id) { id identifier url assignee { isMe }
  state { id name type position } team { states(first: 100) { nodes { id name type position } } } } }`
	var out struct {
		Issue *struct {
			ID, Identifier, URL string
			Assignee            *struct{ IsMe bool }
			State               State
			Team                struct{ States struct{ Nodes []State } }
		}
	}
	if err := c.do(ctx, q, map[string]any{"id": identifier}, &out); err != nil {
		return Target{}, err
	}
	if out.Issue == nil {
		return Target{}, fmt.Errorf("la tarea %s no existe o tu key no la ve", identifier)
	}
	is := out.Issue
	return Target{ID: is.ID, Identifier: is.Identifier, URL: is.URL, Mine: is.Assignee != nil && is.Assignee.IsMe,
		State: is.State, States: is.Team.States.Nodes}, nil
}

// Find busca un estado del equipo por nombre, sin distinguir mayúsculas.
func (t Target) Find(name string) (State, error) {
	for _, s := range t.States {
		if strings.EqualFold(strings.TrimSpace(s.Name), strings.TrimSpace(name)) {
			return s, nil
		}
	}
	names := make([]string, len(t.States))
	for i, s := range t.States {
		names[i] = s.Name
	}
	return State{}, fmt.Errorf("el equipo de %s no tiene el estado %q; tiene: %s", t.Identifier, name, strings.Join(names, ", "))
}

// order son los tipos de estado de Linear en el orden del flujo.
var order = []string{"triage", "backlog", "unstarted", "started", "completed"}

// Ahead indica que la tarea ya está en to o más adelante (o cancelada):
// moverla sería devolverla, y eso lo decide una persona.
func (t Target) Ahead(to State) bool {
	if t.State.ID == to.ID {
		return true
	}
	now, want := slices.Index(order, t.State.Type), slices.Index(order, to.Type)
	if now < 0 || want < 0 {
		return true // cancelada, duplicada o un tipo que sq no conoce
	}
	return now > want || (now == want && t.State.Position >= to.Position)
}

// CommentID es el id con el que se publica un texto en una tarea. Sale del
// texto y no del azar: repetir la publicación (se cortó la red, se corrió dos
// veces) apunta al mismo comentario en vez de duplicarlo.
func CommentID(issueID, body string) string {
	b := sha256.Sum256([]byte(issueID + "\x00" + body))
	b[6] = b[6]&0x0f | 0x40 // versión 4: el formato que pide Linear
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// Comment publica body en la tarea y devuelve su enlace. Si ese mismo texto
// ya está publicado no lo repite: created sale en false.
func (c *Client) Comment(ctx context.Context, issueID, body string) (url string, created bool, err error) {
	id := CommentID(issueID, body)
	var found struct{ Comment *struct{ URL string } }
	err = c.do(ctx, `query($id: String!) { comment(id: $id) { url } }`, map[string]any{"id": id}, &found)
	switch {
	case err == nil && found.Comment != nil:
		return found.Comment.URL, false, nil
	case err != nil && !strings.Contains(err.Error(), "Entity not found"):
		return "", false, err
	}
	var out struct {
		CommentCreate struct {
			Success bool
			Comment *struct{ URL string }
		}
	}
	err = c.do(ctx, `mutation($input: CommentCreateInput!) { commentCreate(input: $input) { success comment { url } } }`,
		map[string]any{"input": map[string]any{"id": id, "issueId": issueID, "body": body}}, &out)
	if err != nil {
		return "", false, err
	}
	if !out.CommentCreate.Success || out.CommentCreate.Comment == nil {
		return "", false, errors.New("Linear no confirmó el comentario")
	}
	return out.CommentCreate.Comment.URL, true, nil
}

// Upsert deja en la tarea un comentario con ese id y ese texto: lo crea la
// primera vez y después lo actualiza, sin llenar la tarea de avisos.
func (c *Client) Upsert(ctx context.Context, issueID, id, body string) error {
	var up struct{ CommentUpdate struct{ Success bool } }
	err := c.do(ctx, `mutation($id: String!, $input: CommentUpdateInput!) { commentUpdate(id: $id, input: $input) { success } }`,
		map[string]any{"id": id, "input": map[string]any{"body": body}}, &up)
	if err == nil && up.CommentUpdate.Success {
		return nil
	}
	if err != nil && !strings.Contains(err.Error(), "Entity not found") {
		return err
	}
	var out struct{ CommentCreate struct{ Success bool } }
	err = c.do(ctx, `mutation($input: CommentCreateInput!) { commentCreate(input: $input) { success } }`,
		map[string]any{"input": map[string]any{"id": id, "issueId": issueID, "body": body}}, &out)
	if err == nil && !out.CommentCreate.Success {
		err = errors.New("Linear no confirmó el comentario")
	}
	return err
}

// Move cambia la tarea de estado.
func (c *Client) Move(ctx context.Context, issueID string, to State) error {
	var out struct{ IssueUpdate struct{ Success bool } }
	err := c.do(ctx, `mutation($id: String!, $input: IssueUpdateInput!) { issueUpdate(id: $id, input: $input) { success } }`,
		map[string]any{"id": issueID, "input": map[string]any{"stateId": to.ID}}, &out)
	if err != nil {
		return err
	}
	if !out.IssueUpdate.Success {
		return fmt.Errorf("Linear no confirmó el cambio a %s", to.Name)
	}
	return nil
}
