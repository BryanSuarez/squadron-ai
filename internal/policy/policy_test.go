package policy

import (
	"reflect"
	"testing"
)

func TestCompileGlob(t *testing.T) {
	tests := []struct {
		pattern, path string
		want          bool
	}{
		{"*.sql", "db/migrations/001.sql", true},
		{"*.sql", "001.sql", true},
		{"**/migrations/**", "src/db/migrations/001_init.ts", true},
		{"**/migrations/**", "migrations/x.sql", true},
		{"infra/*", "infra/main.tf", true},
		{"infra/*", "infra/modules/vpc.tf", false},
		{"wrangler.jsonc", "wrangler.jsonc", true},
		{"wrangler.jsonc", "apps/api/wrangler.jsonc", true},
		{".env*", "config/.env.production", true},
		{"src/?.go", "src/a.go", true},
		{"src/?.go", "src/ab.go", false},
		{"a.b", "axb", false},
	}
	for _, tt := range tests {
		re, err := compileGlob(tt.pattern)
		if err != nil {
			t.Fatalf("%q: %v", tt.pattern, err)
		}
		if got := re.MatchString(tt.path); got != tt.want {
			t.Errorf("%q contra %q = %v, want %v", tt.pattern, tt.path, got, tt.want)
		}
	}
}

func TestEvaluate(t *testing.T) {
	p := Policy{
		SensitivePaths:        []string{"**/migrations/**", ".env*", "wrangler.jsonc"},
		MaxChangedLines:       800,
		TaskBudgetUSD:         5,
		MaxReviewRounds:       3,
		PlanApprovalSizes:     []string{"L", "XL"},
		ProtectedEnvironments: []string{"production"},
	}
	tests := []struct {
		name    string
		change  Change
		reasons []string
	}{
		{
			name:   "merge limpio no escala",
			change: Change{Action: ActionMerge, Files: []string{"src/app.ts"}, ChangedLines: 120, LinkedIssue: "AI-12"},
		},
		{
			name:   "merge con todos los problemas los reporta todos",
			change: Change{Action: ActionMerge, Files: []string{"db/migrations/001.sql", "src/a.ts"}, ChangedLines: 900, ReviewRound: 4, Disagreement: true},
			reasons: []string{
				"el PR no está enlazado a una tarea de Linear",
				"el PR cambia 900 líneas (tope 800)",
				"toca rutas sensibles: db/migrations/001.sql",
				"van 4 rondas de revisión (tope 3)",
				"los revisores no se ponen de acuerdo",
			},
		},
		{
			name:    "plan grande pide aprobación sin importar mayúsculas",
			change:  Change{Action: ActionPlan, Size: "xl"},
			reasons: []string{"plan de una tarea de tamaño XL"},
		},
		{
			name:   "plan pequeño avanza solo",
			change: Change{Action: ActionPlan, Size: "S"},
		},
		{
			name:    "producción siempre pasa por el humano",
			change:  Change{Action: ActionDeploy, Environment: "production"},
			reasons: []string{"despliegue a production"},
		},
		{
			name:   "staging avanza solo",
			change: Change{Action: ActionDeploy, Environment: "staging"},
		},
		{
			name:    "presupuesto e irreversibilidad aplican a cualquier acción",
			change:  Change{Action: ActionDeploy, Environment: "staging", CostUSD: 7.5, Irreversible: true},
			reasons: []string{"el cambio no se puede revertir", "la tarea gastó US$7.50 (tope US$5.00)"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := p.Evaluate(tt.change)
			if got.Escalate != (len(tt.reasons) > 0) {
				t.Fatalf("escalate = %v con motivos %v", got.Escalate, got.Reasons)
			}
			if !reflect.DeepEqual(got.Reasons, tt.reasons) {
				t.Fatalf("motivos =\n%q\nwant\n%q", got.Reasons, tt.reasons)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	if err := (Policy{PlanApprovalSizes: []string{"L", "huge"}, MaxChangedLines: -1}).Validate(); err == nil {
		t.Fatal("se esperaba error por tamaño inválido y límite negativo")
	}
	if err := (Policy{PlanApprovalSizes: []string{"l"}}).Validate(); err != nil {
		t.Fatalf("tamaño en minúsculas debe ser válido: %v", err)
	}
}
