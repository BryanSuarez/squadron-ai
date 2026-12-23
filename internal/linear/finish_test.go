package linear

import (
	"context"
	"regexp"
	"strings"
	"testing"
)

func TestAheadNeverSendsATaskBack(t *testing.T) {
	st := func(id, typ string, pos float64) State { return State{ID: id, Name: id, Type: typ, Position: pos} }
	finished := st("Finished", "started", 1921)
	for _, c := range []struct {
		now  State
		want bool
	}{
		{st("Todo", "unstarted", 1), false},
		{st("In Progress", "started", 2), false},
		{finished, true},
		{st("Testing", "started", 2949), true}, // QA ya la tomó
		{st("Done", "completed", 3), true},
		{st("Trash", "canceled", 0), true},
		{st("Duplicate", "duplicate", 0), true},
	} {
		if got := (Target{State: c.now}).Ahead(finished); got != c.want {
			t.Errorf("desde %s: Ahead = %v, se esperaba %v", c.now.Name, got, c.want)
		}
	}
}

func TestFindNamesTheStatesOfTheTeam(t *testing.T) {
	target := Target{Identifier: "AI-1", States: []State{{ID: "1", Name: "In Progress"}, {ID: "2", Name: "Finished"}}}
	if s, err := target.Find("finished"); err != nil || s.ID != "2" {
		t.Fatalf("s = %+v, err = %v", s, err)
	}
	if _, err := target.Find("Terminada"); err == nil || !strings.Contains(err.Error(), "In Progress, Finished") {
		t.Fatalf("el error debe decir qué estados hay: %v", err)
	}
}

// Publicar dos veces el mismo texto no lo duplica: el id sale del texto.
func TestCommentIsNotRepeated(t *testing.T) {
	saved := map[string]bool{}
	c, _ := client(t, func(q string, vars map[string]any) (int, string) {
		if !strings.Contains(q, "commentCreate") {
			if saved[vars["id"].(string)] {
				return 200, `{"data":{"comment":{"url":"https://linear.app/c/1"}}}`
			}
			return 200, `{"errors":[{"message":"Entity not found: Comment"}]}`
		}
		in := vars["input"].(map[string]any)
		saved[in["id"].(string)] = true
		return 200, `{"data":{"commentCreate":{"success":true,"comment":{"url":"https://linear.app/c/1"}}}}`
	})
	for i, want := range []bool{true, false} {
		url, created, err := c.Comment(context.Background(), "issue-1", "Qué se hizo: algo")
		if err != nil || created != want || url != "https://linear.app/c/1" {
			t.Fatalf("intento %d: url = %q, created = %v, err = %v", i+1, url, created, err)
		}
	}
	if len(saved) != 1 {
		t.Fatalf("se guardaron %d comentarios", len(saved))
	}
	id := CommentID("issue-1", "x")
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(id) {
		t.Fatalf("%q no es un UUID v4", id)
	}
	if id == CommentID("issue-2", "x") || id == CommentID("issue-1", "y") {
		t.Fatal("otra tarea u otro texto son otro comentario")
	}
}

// Un error que no es "no existe" (key inválida, sin permiso) no se confunde
// con que falte el comentario.
func TestCommentStopsOnOtherErrors(t *testing.T) {
	c, _ := client(t, func(q string, vars map[string]any) (int, string) {
		if strings.Contains(q, "commentCreate") {
			t.Fatal("no debía intentar publicar")
		}
		return 200, `{"errors":[{"message":"Invalid scope: read required"}]}`
	})
	if _, _, err := c.Comment(context.Background(), "issue-1", "x"); err == nil || !strings.Contains(err.Error(), "Invalid scope") {
		t.Fatalf("err = %v", err)
	}
}
