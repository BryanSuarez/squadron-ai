package usage

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"time"
)

// El hilo del tech lead (el agente que orquesta: lee la tarea, delega,
// integra) no empieza con un encargo de sq, así que no se reconoce por su
// primer mensaje. Se reconoce por la marca que sq imprime cuando ese hilo
// trabaja en una tarea: "sq-task:<ref>@<creada>". El número es el instante en
// que la base de este dev creó la tarea, así que una marca de otra base (una
// prueba, otro compañero) no se confunde con una tarea real.
//
// Ver la marca no basta: una conversación que solo consulta la tarea
// (sq task show, o leer el hilo de la squad) también la tiene en su registro,
// y cobrarle a la tarea esa conversación entera la dejaría sin presupuesto.
// Cuenta solo la marca que devuelve un comando con el que se dirige la tarea.
const LeadRole = "tech-lead"

// LeadSource separa, en Record.Source, el registro de la tarea a la que se le
// cobra: un mismo hilo puede dirigir varias.
const LeadSource = "#lead:"

const markPrefix = "sq-task:"

var markRe = regexp.MustCompile(`sq-task:([^\s"\\@]+)@(\d{13})`)

// leadsRe reconoce los comandos con los que un hilo dirige una tarea, a
// diferencia de los que solo la consultan (task show, task list, pr show…).
var leadsRe = regexp.MustCompile(`\bsq\s+(?:start|repo\s+prepare|review\s+add|task\s+(?:add|move|classify)|delegate|pr\s+(?:verdict|post|merge|parts)|linear\s+finish)\b`)

// leadWarmup es cuánto antes de la primera marca se le cobra a la tarea: leer
// la skill y la tarea es parte del trabajo; lo que el hilo conversó antes de
// ponerse con ella, no.
const leadWarmup = 15 * time.Minute

// Mark es la marca de una tarea en las salidas de sq.
func Mark(ref string, created time.Time) string {
	return fmt.Sprintf("%s%s@%013d", markPrefix, ref, created.UnixMilli())
}

type mark struct {
	ref   string
	stamp int64
}

// marksIn devuelve la marca de una línea de registro si nombra una sola
// tarea. Un listado (sq task list, sq pr sync) nombra varias: no dice en
// cuál está trabajando el hilo y se ignora.
func marksIn(raw []byte) (mark, bool) {
	if !bytes.Contains(raw, []byte(markPrefix)) {
		return mark{}, false
	}
	var found mark
	for _, m := range markRe.FindAllSubmatch(raw, -1) {
		stamp, _ := strconv.ParseInt(string(m[2]), 10, 64)
		next := mark{string(m[1]), stamp}
		if found != (mark{}) && found != next {
			return mark{}, false
		}
		found = next
	}
	return found, found != mark{}
}

// rawLines recorre un .jsonl entregando la línea cruda y su JSON.
func rawLines(path string, fn func(raw []byte, d map[string]any) bool) error {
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
		if !fn(sc.Bytes(), d) {
			break
		}
	}
	return sc.Err()
}

// mentions dice si un registro contiene alguna marca, sin interpretar su
// JSON: casi ningún registro la tiene y así se descartan rápido.
func mentions(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 256<<20)
	for sc.Scan() {
		if bytes.Contains(sc.Bytes(), []byte(markPrefix)) {
			return true, nil
		}
	}
	return false, sc.Err()
}

// spans reparte el consumo de un hilo entre las tareas que atendió: cada
// respuesta se le cobra a la última tarea que el hilo dirigió con sq. Lo justo
// anterior a la primera marca (leer la skill, leer la tarea) es de la primera.
type spans struct {
	path, provider string
	current        *mark
	pending        []spend // consumo previo a la primera marca
	recs           map[string]*Record
	order          []string
}

type spend struct {
	model              string
	in, cached, output int64
	at                 time.Time
}

func (s *spans) mark(m mark, at time.Time) {
	s.current = &m
	for _, p := range s.pending {
		if !at.IsZero() && !p.at.IsZero() && at.Sub(p.at) > leadWarmup {
			continue
		}
		s.add(p)
	}
	s.pending = nil
}

func (s *spans) add(u spend) {
	if s.current == nil {
		s.pending = append(s.pending, u)
		return
	}
	key := s.current.ref + "#" + u.model
	rec := s.recs[key]
	if rec == nil {
		if s.recs == nil {
			s.recs = map[string]*Record{}
		}
		rec = &Record{
			Source: s.path + LeadSource + key, Provider: s.provider, Model: u.model,
			Role: LeadRole, Ref: s.current.ref, TaskStamp: s.current.stamp, StartedAt: u.at,
		}
		s.recs[key] = rec
		s.order = append(s.order, key)
	}
	rec.Calls++
	rec.InputTokens += u.in
	rec.CachedTokens += u.cached
	rec.OutputTokens += u.output
	if u.at.Before(rec.StartedAt) {
		rec.StartedAt = u.at
	}
	if u.at.After(rec.FinishedAt) {
		rec.FinishedAt = u.at
	}
}

func (s *spans) records() []Record {
	out := make([]Record, 0, len(s.order))
	for _, k := range s.order {
		out = append(out, *s.recs[k])
	}
	return out
}

// leadClaude lee un registro de Claude Code que no empezó con un encargo y
// devuelve lo que gastó en cada tarea de la squad que orquestó.
func leadClaude(path string) ([]Record, error) {
	if ok, err := mentions(path); err != nil || !ok {
		return nil, err
	}
	type call struct {
		usage map[string]any
		model string
		at    time.Time
		line  int
	}
	type change struct {
		line int
		mark mark
		at   time.Time
	}
	perMessage := map[string]*call{} // el uso se repite por bloque: vale el último, en la línea del primero
	var changes []change
	leads := map[string]bool{} // llamadas a herramientas que dirigen una tarea
	n := 0
	err := rawLines(path, func(raw []byte, d map[string]any) bool {
		n++
		msg := obj(d["message"])
		blocks, _ := msg["content"].([]any)
		answers := false // la línea trae la salida de una de esas llamadas
		for _, b := range blocks {
			switch block := obj(b); str(block["type"]) {
			case "tool_use":
				if leadsRe.MatchString(str(obj(block["input"])["command"])) {
					leads[str(block["id"])] = true
				}
			case "tool_result":
				answers = answers || leads[str(block["tool_use_id"])]
			}
		}
		if answers {
			if m, ok := marksIn(raw); ok {
				changes = append(changes, change{n, m, ts(d["timestamp"])})
			}
		}
		if u := obj(msg["usage"]); u != nil && str(msg["id"]) != "" {
			id := str(msg["id"])
			if c := perMessage[id]; c != nil {
				c.usage = u
			} else {
				perMessage[id] = &call{u, str(msg["model"]), ts(d["timestamp"]), n}
			}
		}
		return true
	})
	if err != nil || len(changes) == 0 {
		return nil, err
	}
	calls := make([]*call, 0, len(perMessage))
	for _, c := range perMessage {
		calls = append(calls, c)
	}
	slices.SortFunc(calls, func(a, b *call) int { return a.line - b.line })
	s := spans{path: path, provider: "claudeAgent"}
	next := 0
	for _, c := range calls {
		for next < len(changes) && changes[next].line <= c.line {
			s.mark(changes[next].mark, changes[next].at)
			next++
		}
		s.add(spend{
			model:  c.model,
			in:     num(c.usage["input_tokens"]) + num(c.usage["cache_creation_input_tokens"]),
			cached: num(c.usage["cache_read_input_tokens"]),
			output: num(c.usage["output_tokens"]),
			at:     c.at,
		})
	}
	if s.current == nil { // todas las marcas llegaron después de la última respuesta
		s.mark(changes[0].mark, changes[0].at)
	}
	return s.records(), nil
}

// leadCodex hace lo mismo con un registro de Codex, que guarda el total
// acumulado del hilo: lo de cada tramo es la diferencia entre totales.
func leadCodex(path string) ([]Record, error) {
	if ok, err := mentions(path); err != nil || !ok {
		return nil, err
	}
	s := spans{path: path, provider: "codex"}
	model := ""
	leads := map[string]bool{} // llamadas a herramientas que dirigen una tarea
	marked := false
	var prevIn, prevCached, prevOut int64
	err := rawLines(path, func(raw []byte, d map[string]any) bool {
		pl := obj(d["payload"])
		switch {
		case str(pl["type"]) == "turn_context" && str(pl["model"]) != "":
			model = str(pl["model"])
		case str(pl["type"]) == "thread_settings_applied" && model == "":
			model = str(obj(pl["thread_settings"])["model"])
		}
		switch str(pl["type"]) {
		case "function_call", "custom_tool_call", "local_shell_call":
			// Según la versión, el comando va en arguments, input o action.
			if leadsRe.Match(raw) {
				leads[str(pl["call_id"])] = true
			}
		case "function_call_output", "custom_tool_call_output", "local_shell_call_output":
			if m, ok := marksIn(raw); ok && leads[str(pl["call_id"])] {
				marked = true
				s.mark(m, ts(d["timestamp"]))
			}
		}
		if str(pl["type"]) == "token_count" && obj(pl["info"]) != nil {
			total := obj(obj(pl["info"])["total_token_usage"])
			cached := num(total["cached_input_tokens"])
			in, out := num(total["input_tokens"])-cached, num(total["output_tokens"])
			// Un total que baja es un hilo compactado o reiniciado: se
			// vuelve a contar desde ahí, sin restar.
			if in < prevIn || cached < prevCached || out < prevOut {
				prevIn, prevCached, prevOut = 0, 0, 0
			}
			if in != prevIn || cached != prevCached || out != prevOut {
				s.add(spend{model: model, in: in - prevIn, cached: cached - prevCached, output: out - prevOut, at: ts(d["timestamp"])})
			}
			prevIn, prevCached, prevOut = in, cached, out
		}
		return true
	})
	if err != nil || !marked {
		return nil, err
	}
	return s.records(), nil
}
