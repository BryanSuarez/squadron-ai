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
			cons:        Constraints{Avoid: []string{"codex"}},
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

// hubCatalog tiene la cuenta personal y el hub de los dos proveedores, como
// la máquina de un dev de Evaluar.
func hubCatalog(t *testing.T) *Catalog {
	t.Helper()
	data, err := os.ReadFile("testdata/capabilities_hub.json")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := ParseCatalog(data)
	if err != nil {
		t.Fatal(err)
	}
	return cat
}

func TestResolveFamilies(t *testing.T) {
	cat := hubCatalog(t)
	hub := []string{"claudeHub", "codexHub"}
	tests := []struct {
		name       string
		candidates []string
		cons       Constraints
		want       string // instancia elegida
		wantFamily string
		wantErr    error
	}{
		{
			name:       "un driver sin preferencia usa la instancia que se llama igual",
			candidates: []string{"claudeAgent/claude-opus-5-5@high"},
			want:       "claudeAgent", wantFamily: "claudeAgent",
		},
		{
			name:       "prefer_providers pone el hub de Claude primero",
			candidates: []string{"claudeAgent/claude-opus-5-5@high"},
			cons:       Constraints{Prefer: hub},
			want:       "claudeHub", wantFamily: "claudeAgent",
		},
		{
			name:       "prefer_providers pone el hub de Codex primero",
			candidates: []string{"codex/gpt-6.2-sol@high"},
			cons:       Constraints{Prefer: hub},
			want:       "codexHub", wantFamily: "codex",
		},
		{
			name:       "una instancia concreta queda fija aunque se prefiera otra",
			candidates: []string{"claudeHub/claude-opus-5-5@high"},
			cons:       Constraints{Prefer: []string{"claudeAgent"}},
			want:       "claudeHub", wantFamily: "claudeAgent",
		},
		{
			name:       "evitar el hub de Codex evita también la cuenta personal",
			candidates: []string{"codex/gpt-6.2-sol@high", "claudeAgent/claude-opus-5-5@high"},
			cons:       Constraints{Avoid: []string{"codexHub"}, Prefer: hub},
			want:       "claudeHub", wantFamily: "claudeAgent",
		},
		{
			name:       "evitar por driver descarta todas sus instancias",
			candidates: []string{"claudeAgent/claude-opus-5-5@high", "codex/gpt-6.2-sol@high"},
			cons:       Constraints{Avoid: []string{"claudeAgent"}, Prefer: hub},
			want:       "codexHub", wantFamily: "codex",
		},
		{
			name:       "la herramienta se busca por instancia: el hub sin Linear cede a la personal",
			candidates: []string{"codex/gpt-6.2-astra@low"},
			cons:       Constraints{Prefer: hub, Requires: []string{"linear"}, ProviderTools: map[string][]string{"codex": {"linear"}}},
			want:       "codex", wantFamily: "codex",
		},
		{
			name:       "otro driver es otra familia aunque sirva el mismo modelo",
			candidates: []string{"opencodeHub/gpt-6.2-sol"},
			cons:       Constraints{Avoid: []string{"codex"}},
			want:       "opencodeHub", wantFamily: "opencode",
		},
		{
			name:       "sin instancias del driver no hay candidato",
			candidates: []string{"grok/grok-build"},
			wantErr:    ErrNoCandidate,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := cat.Resolve(tt.candidates, tt.cons)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v (skipped %+v)", err, tt.wantErr, res.Skipped)
			}
			if res.Target.ProviderInstanceID != tt.want || res.Family != tt.wantFamily {
				t.Fatalf("instancia %q familia %q, want %q %q (skipped %+v)",
					res.Target.ProviderInstanceID, res.Family, tt.want, tt.wantFamily, res.Skipped)
			}
		})
	}
}

func TestFamily(t *testing.T) {
	cat := hubCatalog(t)
	for in, want := range map[string]string{
		"claudeHub":   "claudeAgent",
		"claudeAgent": "claudeAgent",
		"codexHub":    "codex",
		"codex":       "codex",
		"opencodeHub": "opencode",
		"desconocida": "desconocida",
		"":            "",
	} {
		if got := cat.Family(in); got != want {
			t.Errorf("Family(%q) = %q, want %q", in, got, want)
		}
	}
}
