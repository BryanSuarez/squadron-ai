package gate

import (
	"slices"
	"strings"
	"testing"

	"github.com/BryanSuarez/squadron-ai/internal/config"
	"github.com/BryanSuarez/squadron-ai/internal/task"
)

func cfg(t *testing.T, autonomy int) *config.Config {
	t.Helper()
	return &config.Config{
		Roles: map[string]config.Role{
			"linear-ops":   {Kind: "general"},
			"data-analyst": {Kind: "research"},
			"planner":      {Kind: "design"},
			"developer":    {Kind: "implementation"},
		},
		TriageRoles: []string{"linear-ops"},
		TaskTypes: map[string]config.TaskType{
			"report": {Roles: []string{"data-analyst"}, Autonomy: autonomy},
			"code":   {Roles: []string{"planner", "developer"}, Autonomy: autonomy},
		},
	}
}

func TestDelegationIsBlockedUntilItIsUnderstood(t *testing.T) {
	c := cfg(t, 0)
	cases := []struct {
		name, taskType, role string
		st                   Status
		want                 string // vacío = permitido
	}{
		{"triaje siempre puede leer", "", "linear-ops", nil, ""},
		{"sin clasificar no se construye", "", "developer", nil, "no está clasificada"},
		{"un informe no usa desarrolladores", "report", "developer", Status{Understanding: "approved"}, "no trabaja en tareas de tipo"},
		{"sin entendimiento aprobado", "report", "data-analyst", Status{Understanding: "pending"}, "entendimiento"},
		{"entendimiento rechazado", "report", "data-analyst", Status{Understanding: "rejected"}, "entendimiento"},
		{"informe con entendimiento aprobado", "report", "data-analyst", Status{Understanding: "approved"}, ""},
		{"planificar no exige plan aprobado", "code", "planner", Status{Understanding: "approved"}, ""},
		{"código sin plan aprobado", "code", "developer", Status{Understanding: "approved"}, "plan"},
		{"código con plan aprobado", "code", "developer", Status{Understanding: "approved", Plan: "approved"}, ""},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckDelegation(c, task.KindIssue, tt.taskType, tt.role, c.Roles[tt.role], tt.st)
			if tt.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

// Quien despliega no recibe el encargo hasta que el humano aprueba el
// despliegue: la compuerta no depende de que el tech lead mueva la tarea.
func TestDeployerWaitsForTheDeployGate(t *testing.T) {
	c := cfg(t, 0)
	c.Roles[deployRole] = config.Role{Kind: "general"}
	code := c.TaskTypes["code"]
	code.Roles = append(code.Roles, deployRole)
	c.TaskTypes["code"] = code
	ready := Status{Understanding: "approved", Plan: "approved", Delivery: "approved"}
	err := CheckDelegation(c, task.KindIssue, "code", deployRole, c.Roles[deployRole], ready)
	if err == nil || !strings.Contains(err.Error(), "despliegue") {
		t.Fatalf("sin deploy aprobado: err = %v", err)
	}
	ready[Deploy] = "approved"
	if err := CheckDelegation(c, task.KindIssue, "code", deployRole, c.Roles[deployRole], ready); err != nil {
		t.Fatalf("con deploy aprobado: %v", err)
	}
	// En el nivel 2 el despliegue no es compuerta fija: lo decide la política
	// (sq policy check -action deploy) según el ambiente.
	code.Autonomy = 2
	c.TaskTypes["code"] = code
	if err := CheckDelegation(c, task.KindIssue, "code", deployRole, c.Roles[deployRole], Status{Understanding: "approved"}); err != nil {
		t.Fatalf("nivel 2: %v", err)
	}
}

func TestAutonomousLevelStillAsksForUnderstanding(t *testing.T) {
	c := cfg(t, 2)
	if err := CheckDelegation(c, task.KindIssue, "code", "developer", c.Roles["developer"], Status{}); err == nil {
		t.Fatal("el nivel 2 también exige entendimiento")
	}
	if err := CheckDelegation(c, task.KindIssue, "code", "developer", c.Roles["developer"], Status{Understanding: "approved"}); err != nil {
		t.Fatalf("en nivel 2 el plan no es obligatorio: %v", err)
	}
}

func TestMoves(t *testing.T) {
	c := cfg(t, 0)
	if err := CheckMove(c, task.KindIssue, "", task.Planning, nil); err == nil {
		t.Fatal("sin clasificar no se planifica")
	}
	if err := CheckMove(c, task.KindIssue, "code", task.Implementing, Status{Understanding: "approved"}); err == nil {
		t.Fatal("sin plan aprobado no se construye")
	}
	if err := CheckMove(c, task.KindIssue, "report", task.Done, Status{Understanding: "approved"}); err == nil {
		t.Fatal("en nivel 0 la entrega se aprueba")
	}
	if err := CheckMove(c, task.KindPRReview, "", task.Done, nil); err == nil {
		t.Fatal("en nivel 0 el merge se aprueba")
	}
	if err := CheckMove(cfg(t, 1), task.KindIssue, "report", task.Done, Status{Understanding: "approved"}); err != nil {
		t.Fatalf("en nivel 1 la entrega no requiere aprobación: %v", err)
	}
	if err := CheckMove(c, task.KindIssue, "code", task.QA, nil); err != nil {
		t.Fatalf("pasar a QA no tiene compuerta propia: %v", err)
	}
}

func TestAssess(t *testing.T) {
	ok := func(n int) []bool {
		out := make([]bool, n)
		for i := range out {
			out[i] = true
		}
		return out
	}
	if got := Assess("report", 0, ok(9)); got.SuggestedLevel != 0 {
		t.Fatalf("9 aprobaciones no alcanzan: %+v", got)
	}
	if got := Assess("report", 0, ok(10)); got.SuggestedLevel != 1 {
		t.Fatalf("10 seguidas suben: %+v", got)
	}
	if got := Assess("report", 2, ok(30)); got.SuggestedLevel != 2 {
		t.Fatalf("no hay nivel 3: %+v", got)
	}
	withRejections := append(ok(20), false, true, false)
	if got := Assess("code", 1, withRejections); got.SuggestedLevel != 0 || got.Rejections != 2 {
		t.Fatalf("2 rechazos recientes bajan: %+v", got)
	}
	if got := Assess("code", 0, append(ok(10), false)); got.SuggestedLevel != 0 {
		t.Fatalf("un rechazo reciente impide subir: %+v", got)
	}
}

func TestForTypeDropsGatesThatDoNotApply(t *testing.T) {
	c := cfg(t, 0)
	got := ForType(c, task.KindIssue, "report")
	if slices.Contains(got, Plan) || slices.Contains(got, Deploy) || !slices.Contains(got, Understanding) || !slices.Contains(got, Delivery) {
		t.Fatalf("report: %v", got)
	}
	if got := ForType(c, task.KindIssue, "code"); !slices.Contains(got, Plan) {
		t.Fatalf("code: %v", got)
	}
}

// Cada nivel exige lo de siempre; el continuo no espera a nadie para
// construir, pero desplegar y mergear los sigue decidiendo una persona.
func TestRequiredPerLevel(t *testing.T) {
	for _, c := range []struct {
		kind  task.Kind
		level int
		want  []Gate
	}{
		{task.KindIssue, 0, []Gate{Understanding, Plan, Delivery, Deploy}},
		{task.KindIssue, 1, []Gate{Understanding, Plan, Deploy}},
		{task.KindIssue, 2, []Gate{Understanding}},
		{task.KindIssue, Continuous, []Gate{Deploy}},
		{task.KindPRReview, 0, []Gate{Merge}},
		{task.KindPRReview, 1, []Gate{Merge}},
		{task.KindPRReview, 2, nil},
		{task.KindPRReview, Continuous, []Gate{Merge}},
	} {
		if got := Required(c.kind, c.level); !slices.Equal(got, c.want) {
			t.Errorf("%s nivel %d: %v, se esperaba %v", c.kind, c.level, got, c.want)
		}
	}
}
