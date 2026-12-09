// Package usage lee cuántos tokens gastó cada agente de la squad, desde los
// registros que Claude Code y Codex guardan en disco.
//
// Un registro es de la squad si su primer mensaje de usuario es un encargo de
// sq ("# Rol: <rol> · SquadronAI"). Así no se cuentan otras conversaciones,
// aunque mencionen la squad más adelante.
package usage

import (
	"bufio"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type Record struct {
	Source       string    `json:"source"`
	Provider     string    `json:"provider"`
	Model        string    `json:"model"`
	Role         string    `json:"role"`
	Ref          string    `json:"ref"`
	Calls        int       `json:"calls"`
	InputTokens  int64     `json:"inputTokens"`  // entrada sin caché (incluye escritura de caché)
	CachedTokens int64     `json:"cachedTokens"` // entrada leída de caché, mucho más barata
	OutputTokens int64     `json:"outputTokens"` // incluye razonamiento
	StartedAt    time.Time `json:"startedAt"`
	FinishedAt   time.Time `json:"finishedAt"`
}

var (
	roleRe = regexp.MustCompile(`# Rol: (\S+) · SquadronAI`)
	refRe  = regexp.MustCompile(`- Referencia: (\S+)`)
)

// identify extrae rol y referencia de un encargo de sq.
func identify(text string) (role, ref string, ok bool) {
	m := roleRe.FindStringSubmatch(text)
	if m == nil {
		return "", "", false
	}
	if r := refRe.FindStringSubmatch(text); r != nil {
		ref = r[1]
	}
	return m[1], ref, true
}

// files devuelve los .jsonl modificados después de since.
func files(root string, since time.Time) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return filepath.SkipAll
			}
			return err
		}
		if d.IsDir() || !strings.HasSuffix(p, ".jsonl") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.ModTime().After(since) {
			out = append(out, p)
		}
		return nil
	})
	return out, err
}

// lines recorre un .jsonl; las líneas de estos registros pueden ser enormes.
func lines(path string, fn func(map[string]any) bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 256<<20)
	for sc.Scan() {
		var d map[string]any
		if json.Unmarshal(sc.Bytes(), &d) != nil {
			continue
		}
		if !fn(d) {
			break
		}
	}
	return sc.Err()
}

func str(v any) string { s, _ := v.(string); return s }
func num(v any) int64  { f, _ := v.(float64); return int64(f) }
func obj(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func ts(v any) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, str(v))
	return t
}

// text junta el texto de un contenido que puede ser string o lista de bloques.
func text(content any) string {
	if s, ok := content.(string); ok {
		return s
	}
	var b strings.Builder
	list, _ := content.([]any)
	for _, item := range list {
		b.WriteString(str(obj(item)["text"]))
	}
	return b.String()
}

// ScanClaude lee los registros de Claude Code (~/.claude/projects).
func ScanClaude(root string, since time.Time) ([]Record, error) {
	paths, err := files(root, since)
	if err != nil {
		return nil, err
	}
	var out []Record
	for _, p := range paths {
		var rec Record
		seen := false
		perMessage := map[string]map[string]any{} // el uso se repite por bloque: se cuenta una vez por mensaje
		err := lines(p, func(d map[string]any) bool {
			msg := obj(d["message"])
			if !seen {
				if str(d["type"]) != "user" {
					return true
				}
				role, ref, ok := identify(text(msg["content"]))
				if !ok {
					return false // el primer mensaje no es un encargo: no es de la squad
				}
				seen, rec.Role, rec.Ref, rec.StartedAt = true, role, ref, ts(d["timestamp"])
				return true
			}
			if u := obj(msg["usage"]); u != nil && str(msg["id"]) != "" {
				perMessage[str(msg["id"])] = u
				rec.Model = str(msg["model"])
				rec.FinishedAt = ts(d["timestamp"])
			}
			return true
		})
		if err != nil {
			return nil, err
		}
		if !seen {
			continue
		}
		for _, u := range perMessage {
			rec.Calls++
			rec.InputTokens += num(u["input_tokens"]) + num(u["cache_creation_input_tokens"])
			rec.CachedTokens += num(u["cache_read_input_tokens"])
			rec.OutputTokens += num(u["output_tokens"])
		}
		rec.Source, rec.Provider = p, "claudeAgent"
		out = append(out, rec)
	}
	return out, nil
}

// ScanCodex lee los registros de Codex (~/.codex/sessions). El encargo es el
// primer mensaje de usuario que no son las instrucciones de AGENTS.md.
func ScanCodex(root string, since time.Time) ([]Record, error) {
	paths, err := files(root, since)
	if err != nil {
		return nil, err
	}
	var out []Record
	for _, p := range paths {
		var rec Record
		seen, decided := false, false
		var total map[string]any
		err := lines(p, func(d map[string]any) bool {
			pl := obj(d["payload"])
			switch {
			case str(pl["type"]) == "turn_context" && rec.Model == "":
				rec.Model = str(pl["model"])
			case str(pl["type"]) == "thread_settings_applied" && rec.Model == "":
				rec.Model = str(obj(pl["thread_settings"])["model"])
			case !decided && str(pl["type"]) == "message" && str(pl["role"]) == "user":
				if role, ref, ok := identify(text(pl["content"])); ok {
					seen, decided, rec.Role, rec.Ref, rec.StartedAt = true, true, role, ref, ts(d["timestamp"])
				}
			case !decided && (str(pl["type"]) == "function_call" || (str(pl["type"]) == "message" && str(pl["role"]) == "assistant")):
				decided = true // el agente ya respondió sin recibir un encargo de sq
			case str(pl["type"]) == "token_count" && obj(pl["info"]) != nil:
				total = obj(obj(pl["info"])["total_token_usage"])
				rec.FinishedAt = ts(d["timestamp"])
				rec.Calls++
			}
			return seen || !decided // un registro ajeno no se lee entero
		})
		if err != nil {
			return nil, err
		}
		if !seen {
			continue
		}
		if total != nil {
			cached := num(total["cached_input_tokens"])
			rec.InputTokens = num(total["input_tokens"]) - cached
			rec.CachedTokens = cached
			rec.OutputTokens = num(total["output_tokens"])
		}
		rec.Source, rec.Provider = p, "codex"
		out = append(out, rec)
	}
	return out, nil
}
