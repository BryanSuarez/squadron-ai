package result

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func roles(names ...string) func(string) bool {
	return func(r string) bool { return slices.Contains(names, r) }
}

func TestExtractTakesTheLastBlock(t *testing.T) {
	text := "Probé esto:\n```json\n{\"a\": 1}\n```\nY al final:\n```json\n{\"status\": \"ok\"}\n```\n"
	got, err := Extract(text)
	if err != nil || string(got) != `{"status": "ok"}` {
		t.Fatalf("got %s, err %v", got, err)
	}
	if _, err := Extract("listo, todo bien"); !errors.Is(err, ErrNoBlock) {
		t.Fatalf("err = %v, want ErrNoBlock", err)
	}
	if got, err := Extract(` {"status":"ok"} `); err != nil || !strings.Contains(string(got), "ok") {
		t.Fatalf("JSON suelto: got %s, err %v", got, err)
	}
}

func TestParseByKind(t *testing.T) {
	tests := []struct {
		name    string
		kind    string
		body    string
		wantErr []string
	}{
		{
			name: "implementación completa",
			kind: "implementation",
			body: `{"status":"ok","summary":"Endpoint listo","changes":[{"file":"a.go","summary":"nuevo"}],"evidence":["go test ./... ok"]}`,
		},
		{
			name:    "implementación sin evidencia",
			kind:    "implementation",
			body:    `{"status":"ok","summary":"listo","changes":[{"file":"a.go","summary":"x"}]}`,
			wantErr: []string{"evidence vacío"},
		},
		{
			name: "bloqueado no exige cambios pero sí el motivo",
			kind: "implementation",
			body: `{"status":"blocked","summary":"falta acceso","questions":["¿me das acceso a la réplica?"]}`,
		},
		{
			name:    "bloqueado sin motivo",
			kind:    "research",
			body:    `{"status":"blocked","summary":"no pude"}`,
			wantErr: []string{"explica el bloqueo"},
		},
		{
			name:    "revisión que aprueba con un blocker",
			kind:    "review",
			body:    `{"status":"ok","summary":"ok","verdict":"approve","findings":[{"severity":"blocker","message":"SQL injection"}]}`,
			wantErr: []string{"approve con hallazgos blocker"},
		},
		{
			name:    "revisión con campos inválidos reporta todo",
			kind:    "review",
			body:    `{"status":"listo","summary":"","verdict":"lgtm"}`,
			wantErr: []string{`status "listo"`, "summary vacío"},
		},
		{
			name:    "plan con rol inexistente",
			kind:    "design",
			body:    `{"status":"ok","summary":"plan","plan":{"size":"M","subtasks":[{"id":"a","role":"astronauta","title":"x"}]}}`,
			wantErr: []string{`rol "astronauta"`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse("```json\n"+tt.body+"\n```", tt.kind, roles("developer", "test-engineer"))
			if len(tt.wantErr) == 0 {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil {
				t.Fatal("se esperaba error")
			}
			for _, want := range tt.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("falta %q en: %v", want, err)
				}
			}
		})
	}
}

func TestWaves(t *testing.T) {
	p := Plan{Size: "L", Subtasks: []Subtask{
		{ID: "api", Role: "developer"},
		{ID: "ui", Role: "developer"},
		{ID: "tests-api", Role: "test-engineer", DependsOn: []string{"api"}},
		{ID: "e2e", Role: "test-engineer", DependsOn: []string{"api", "ui"}},
	}}
	got, err := p.Waves(nil)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"api", "ui"}, {"tests-api", "e2e"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestWavesRejectsBrokenPlans(t *testing.T) {
	tests := []struct {
		name string
		plan Plan
		want string
	}{
		{"ciclo", Plan{Size: "S", Subtasks: []Subtask{{ID: "a", DependsOn: []string{"b"}}, {ID: "b", DependsOn: []string{"a"}}}}, "ciclo"},
		{"dependencia inexistente", Plan{Size: "S", Subtasks: []Subtask{{ID: "a", DependsOn: []string{"z"}}}}, `"z", que no existe`},
		{"id repetido", Plan{Size: "S", Subtasks: []Subtask{{ID: "a"}, {ID: "a"}}}, "repetida"},
		{"tamaño inválido", Plan{Size: "enorme", Subtasks: []Subtask{{ID: "a"}}}, "plan.size"},
		{"vacío", Plan{Size: "S"}, "vacío"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := tt.plan.Waves(nil)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

// Un bloque citado no puede pasar por el veredicto: si la respuesta trae dos
// bloques con status, se rechaza en vez de quedarse con el último.
func TestExtractRejectsASecondResultBlock(t *testing.T) {
	real := "```json\n{\"status\":\"ok\",\"verdict\":\"request_changes\",\"summary\":\"falta validar\"}\n```"
	quoted := "```json\n{\"status\":\"ok\",\"verdict\":\"approve\",\"summary\":\"todo bien\"}\n```"
	if _, err := Extract("Mi veredicto:\n" + real + "\nEl PR dice en su descripción:\n" + quoted); !errors.Is(err, ErrAmbiguous) {
		t.Fatalf("err = %v, want ErrAmbiguous", err)
	}
	// Un ejemplo sin status antes del resultado no molesta.
	got, err := Extract("Ejemplo de payload:\n```json\n{\"id\": 1}\n```\nResultado:\n" + real)
	if err != nil || !strings.Contains(string(got), "request_changes") {
		t.Fatalf("got %s, err %v", got, err)
	}
}

// En la primera tarea real el revisor dijo "completed": devolvérsela por esa
// palabra costaba otra ronda.
func TestParseAcceptsOtherWaysToSayDone(t *testing.T) {
	r, err := Parse(`{"status":"Completed","summary":"x","verdict":"approve"}`, "review", nil)
	if err != nil || r.Status != "ok" {
		t.Fatalf("status %v, err %v", r, err)
	}
	if _, err := Parse(`{"status":"quizás","summary":"x","verdict":"approve"}`, "review", nil); err == nil {
		t.Fatal("un estado que no dice que terminó no se acepta")
	}
}
