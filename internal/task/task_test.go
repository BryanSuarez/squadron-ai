package task

import "testing"

func TestIssueHappyPath(t *testing.T) {
	path := []State{Queued, Analyzing, Planning, Implementing, QA, Reviewing, PROpen, Deploying, Done}
	for i := 1; i < len(path); i++ {
		if err := CanTransition(path[i-1], path[i]); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPRReviewPath(t *testing.T) {
	path := []State{Queued, Reviewing, ChangesRequested, Reviewing, Done}
	for i := 1; i < len(path); i++ {
		if err := CanTransition(path[i-1], path[i]); err != nil {
			t.Fatal(err)
		}
	}
}

func TestClosedStatesDoNotMove(t *testing.T) {
	for _, from := range []State{Done, Failed} {
		if !from.Closed() {
			t.Fatalf("%s debería estar cerrado", from)
		}
		if err := CanTransition(from, Analyzing); err == nil {
			t.Fatalf("%s no debería poder moverse", from)
		}
	}
}

func TestSkippingQAIsRejected(t *testing.T) {
	if err := CanTransition(Implementing, PROpen); err == nil {
		t.Fatal("no se puede abrir PR sin pasar por QA y revisión")
	}
}

func TestParse(t *testing.T) {
	if _, err := ParseState("done"); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseState("volando"); err == nil {
		t.Fatal("se esperaba error")
	}
	if _, err := ParseKind("pr-review"); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseKind("bug"); err == nil {
		t.Fatal("se esperaba error")
	}
}

// Una tarea fallida se puede reintentar; una entregada es final.
func TestFailedTasksCanBeRetried(t *testing.T) {
	if err := CanTransition(Failed, Queued); err != nil {
		t.Fatal(err)
	}
	if err := CanTransition(Done, Queued); err == nil {
		t.Fatal("done es final: lo que sigue es otra tarea")
	}
	if !Failed.Closed() {
		t.Fatal("failed sigue contando como tarea que no avanza sola")
	}
}
