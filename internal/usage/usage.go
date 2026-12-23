// Package usage lee cuántos tokens gastó cada agente de la squad, desde los
// registros que Claude Code y Codex guardan en disco.
//
// Un registro es de un especialista si su primer mensaje de usuario es un
// encargo de sq ("# Rol: <rol> · SquadronAI"), y del tech lead si sq le
// respondió con la marca de una tarea (lead.go). Así no se cuentan otras
// conversaciones, aunque mencionen la squad más adelante.
package usage

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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
	// TaskStamp viene solo en los registros del hilo del tech lead: el
	// instante de creación de la tarea según la marca que leyó. Quien guarda
	// el registro comprueba que coincida con la tarea de su base.
	TaskStamp int64 `json:"-"`
}

var (
	roleRe = regexp.MustCompile(`# Rol: (\S+) · SquadronAI`)
	refRe  = regexp.MustCompile(`- Referencia: (\S+)`)
	// fileRe es el archivo del encargo que nombra el puntero de sq delegate.
	fileRe = regexp.MustCompile("Tu encargo completo está en `([^`]+\\.md)`")
)

// identify extrae rol y referencia de un encargo de sq.
func identify(text string) (role, ref string, ok bool) {
	m := roleRe.FindStringSubmatch(text)
	if m == nil {
		return "", "", false
	}
	r := refRe.FindStringSubmatch(text)
	if r == nil {
		// El tech lead a veces recorta el puntero al delegar. El archivo del
		// encargo lo escribió sq y dice de qué tarea es: sin esto, lo que
		// gasta el especialista no contaría para el tope de ninguna.
		if f := fileRe.FindStringSubmatch(text); f != nil {
			if data, err := os.ReadFile(f[1]); err == nil {
				r = refRe.FindStringSubmatch(string(data))
			}
		}
	}
	if r != nil {
		ref = r[1]
	}
	return m[1], ref, true
}

// files devuelve los .jsonl modificados después de since, y lo que no pudo
// leer. Sigue los enlaces simbólicos (la carpeta de registros o una de sus
// subcarpetas puede ser un enlace a otro disco): sin seguirlos el consumo
// sale en cero y el tope de gasto nunca se alcanza.
func files(root string, since time.Time) (out, skipped []string) {
	seen := map[string]bool{}
	var walk func(dir string)
	walk = func(dir string) {
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			if !os.IsNotExist(err) {
				skipped = append(skipped, dir+": "+err.Error())
			}
			return
		}
		if seen[real] {
			return // un enlace que apunta a una carpeta ya recorrida
		}
		seen[real] = true
		entries, err := os.ReadDir(real)
		if err != nil {
			if !os.IsNotExist(err) {
				skipped = append(skipped, dir+": "+err.Error())
			}
			return
		}
		for _, e := range entries {
			p := filepath.Join(dir, e.Name())
			info, err := os.Stat(p) // Stat y no Lstat: resuelve el enlace
			if err != nil {
				if !os.IsNotExist(err) { // un enlace roto no es un registro
					skipped = append(skipped, p+": "+err.Error())
				}
				continue
			}
			switch {
			case info.IsDir():
				walk(p)
			case strings.HasSuffix(p, ".jsonl") && info.ModTime().After(since):
				out = append(out, p)
			}
		}
	}
	walk(root)
	return out, skipped
}

// Logs son los registros que un escaneo desde since va a leer.
func Logs(root string, since time.Time) []string {
	out, _ := files(root, since)
	return out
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

// ScanClaude lee los registros de Claude Code (~/.claude/projects). Un
// registro que no se puede leer se salta y se devuelve en skipped: uno dañado
// no puede dejar sin contar a todos los demás.
//
// Una sesión que cambió de modelo a mitad de camino da un Record por modelo,
// para que cada tramo se cobre a su precio. El primero conserva la ruta del
// archivo como Source; los demás llevan "#<modelo>" al final.
func ScanClaude(root string, since time.Time) (out []Record, skipped []string, err error) {
	paths, skipped := files(root, since)
	for _, p := range paths {
		var base Record
		seen := false
		type call struct {
			usage map[string]any
			model string
			at    time.Time
		}
		perMessage := map[string]call{} // el uso se repite por bloque: se cuenta una vez por mensaje
		var order []string              // modelos en el orden en que aparecen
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
				seen, base.Role, base.Ref, base.StartedAt = true, role, ref, ts(d["timestamp"])
				return true
			}
			if u := obj(msg["usage"]); u != nil && str(msg["id"]) != "" {
				model := str(msg["model"])
				perMessage[str(msg["id"])] = call{u, model, ts(d["timestamp"])}
				if !slices.Contains(order, model) {
					order = append(order, model)
				}
			}
			return true
		})
		if err != nil {
			skipped = append(skipped, p+": "+err.Error())
			continue
		}
		if !seen {
			lead, err := leadClaude(p)
			if err != nil {
				skipped = append(skipped, p+": "+err.Error())
			}
			out = append(out, lead...)
			continue
		}
		byModel := map[string]*Record{}
		for _, c := range perMessage {
			rec := byModel[c.model]
			if rec == nil {
				rec = &Record{Provider: "claudeAgent", Model: c.model, Role: base.Role, Ref: base.Ref, StartedAt: base.StartedAt}
				byModel[c.model] = rec
			}
			rec.Calls++
			rec.InputTokens += num(c.usage["input_tokens"]) + num(c.usage["cache_creation_input_tokens"])
			rec.CachedTokens += num(c.usage["cache_read_input_tokens"])
			rec.OutputTokens += num(c.usage["output_tokens"])
			if c.at.After(rec.FinishedAt) {
				rec.FinishedAt = c.at
			}
		}
		if len(order) == 0 { // el encargo llegó y el agente aún no respondió
			base.Source, base.Provider = p, "claudeAgent"
			out = append(out, base)
			continue
		}
		for i, model := range order {
			rec := byModel[model]
			rec.Source = p
			if i > 0 {
				rec.Source = p + "#" + model
			}
			out = append(out, *rec)
		}
	}
	return out, skipped, nil
}

// ScanCodex lee los registros de Codex (~/.codex/sessions). El encargo es el
// primer mensaje de usuario que no son las instrucciones de AGENTS.md.
func ScanCodex(root string, since time.Time) (out []Record, skipped []string, err error) {
	paths, skipped := files(root, since)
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
			skipped = append(skipped, p+": "+err.Error())
			continue
		}
		if !seen {
			lead, err := leadCodex(p)
			if err != nil {
				skipped = append(skipped, p+": "+err.Error())
			}
			out = append(out, lead...)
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
	return out, skipped, nil
}
