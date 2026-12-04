package models

import (
	"errors"
	"os"
	"reflect"
	"testing"
)

func loadCatalog(t *testing.T) *Catalog {
	t.Helper()
	data, err := os.ReadFile("testdata/capabilities.json")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := ParseCatalog(data)
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

func TestParseCandidate(t *testing.T) {
	tests := []struct {
		in      string
		want    Candidate
		wantErr bool
	}{
		{in: "codex/gpt-6.2-sol@xhigh", want: Candidate{Provider: "codex", Model: "gpt-6.2-sol", Effort: "xhigh"}},
		{in: "claudeAgent/claude-opus-5-5", want: Candidate{Provider: "claudeAgent", Model: "claude-opus-5-5"}},
		{in: "gpt-6.2-sol", wantErr: true},
		{in: "codex/", wantErr: true},
		{in: "codex/@high", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseCandidate(tt.in)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestResolve(t *testing.T) {
	cat := loadCatalog(t)
	tests := []struct {
		name        string
		candidates  []string
		cons        Constraints
		want        Target
		wantSkipped int
		wantErr     error
	}{
		{
			name:       "primer candidato con la opción de esfuerzo de Claude",
			candidates: []string{"claudeAgent/claude-opus-5-5@xhigh", "codex/gpt-6.2-sol@xhigh"},
			want:       Target{ProviderInstanceID: "claudeAgent", Model: "claude-opus-5-5", Options: []Option{{ID: "effort", Value: "xhigh"}}},
		},
		{
			name:       "Codex nombra distinto el esfuerzo",
			candidates: []string{"codex/gpt-6.2-sol@high"},
			want:       Target{ProviderInstanceID: "codex", Model: "gpt-6.2-sol", Options: []Option{{ID: "reasoningEffort", Value: "high"}}},
		},
		{
			name:        "proveedor deshabilitado pasa al siguiente",
			candidates:  []string{"grok/grok-build", "codex/gpt-6.2-astra@low"},
			want:        Target{ProviderInstanceID: "codex", Model: "gpt-6.2-astra", Options: []Option{{ID: "reasoningEffort", Value: "low"}}},
			wantSkipped: 1,
		},
		{
			name:        "esfuerzo no soportado pasa al siguiente",
			candidates:  []string{"claudeAgent/claude-haiku-5-5@max", "claudeAgent/claude-haiku-5-5@low"},
			want:        Target{ProviderInstanceID: "claudeAgent", Model: "claude-haiku-5-5", Options: []Option{{ID: "effort", Value: "low"}}},
			wantSkipped: 1,
		},
		{
			name:        "revisor cruzado evita al proveedor que escribió",
			candidates:  []string{"codex/gpt-6.2-sol@high", "claudeAgent/claude-opus-5-5@high"},
			cons:        Constraints{Avoid: "codex"},
			want:        Target{ProviderInstanceID: "claudeAgent", Model: "claude-opus-5-5", Options: []Option{{ID: "effort", Value: "high"}}},
			wantSkipped: 1,
		},
		{
			name:        "solo el proveedor con la herramienta pedida",
			candidates:  []string{"claudeAgent/claude-haiku-5-5@low", "codex/gpt-6.2-astra@low"},
			cons:        Constraints{Requires: []string{"linear"}, ProviderTools: map[string][]string{"codex": {"linear"}}},
			want:        Target{ProviderInstanceID: "codex", Model: "gpt-6.2-astra", Options: []Option{{ID: "reasoningEffort", Value: "low"}}},
			wantSkipped: 1,
		},
		{
			name:       "sin esfuerzo usa el valor por defecto",
			candidates: []string{"claudeAgent/claude-fixed"},
			want:       Target{ProviderInstanceID: "claudeAgent", Model: "claude-fixed"},
		},
		{
			name:        "ninguno disponible",
			candidates:  []string{"openrouter/x", "codex/no-existe", "claudeAgent/claude-fixed@high"},
			wantSkipped: 3,
			wantErr:     ErrNoCandidate,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := cat.Resolve(tt.candidates, tt.cons)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if !reflect.DeepEqual(res.Target, tt.want) {
				t.Fatalf("target = %+v, want %+v", res.Target, tt.want)
			}
			if len(res.Skipped) != tt.wantSkipped {
				t.Fatalf("skipped = %+v, want %d", res.Skipped, tt.wantSkipped)
			}
		})
	}
}
