// Package gate decide en qué momentos la squad necesita la aprobación del
// humano, según el tipo de tarea y su nivel de autonomía, y bloquea lo que
// intente avanzar sin ella.
//
// Estas reglas las aplica sq, no un modelo: un agente no puede saltárselas
// por interpretar mal una instrucción.
package gate

import (
	"fmt"
	"slices"

	"github.com/BryanSuarez/squadron-ai/internal/config"
	"github.com/BryanSuarez/squadron-ai/internal/task"
)

type Gate string

const (
	// Understanding: qué se pide, qué se entrega y qué no se hará.
	Understanding Gate = "understanding"
	// Plan: cómo se va a construir, antes de escribir código.
	Plan Gate = "plan"
	// Delivery: el entregable (PR abierto o informe final) antes de publicarlo.
	Delivery Gate = "delivery"
	// Publish: publicar en GitHub la revisión de un PR del equipo. Se exige en
	// modo calibración (review.mode), mientras el humano compara lo que dice
	// la squad con lo que habría dicho él.
	Publish Gate = "publish"
	// Merge: mergear un PR del equipo.
	Merge Gate = "merge"
	// Deploy: desplegar.
	Deploy Gate = "deploy"
	// Budget: seguir trabajando en una tarea que pasó su tope de tokens o de
	// dólares. Nunca se exige de entrada: sq la pide cuando el gasto pasa el
	// tope, y cada aprobación suma otro tope completo.
	Budget Gate = "budget"
)

var all = []Gate{Understanding, Plan, Delivery, Publish, Merge, Deploy, Budget}

func Parse(s string) (Gate, error) {
	g := Gate(s)
	if slices.Contains(all, g) {
		return g, nil
	}
	return "", fmt.Errorf("compuerta %q: se espera una de %v", s, all)
}

// Status es la última decisión de cada compuerta de una tarea:
// pending, approved o rejected. Sin fila = nunca se propuso.
type Status map[Gate]string

func (s Status) Approved(g Gate) bool { return s[g] == "approved" }

// Continuous es el nivel en que la squad trabaja hasta terminar sin preguntar.
const Continuous = 3

// Levels describe cada nivel de autonomía.
var Levels = map[int]string{
	0: "copiloto: el humano aprueba entendimiento, plan, entrega y despliegue",
	1: "supervisado: el humano aprueba entendimiento, plan y despliegue",
	2: "autónomo: el humano aprueba el entendimiento; lo demás solo si la política escala",
	3: "continuo: la squad trabaja hasta terminar sin preguntar; el humano revisa el PR y aprueba el despliegue",
}

// Required devuelve las compuertas obligatorias para un tipo de tarea y un
// nivel. Hasta el nivel 2 el entendimiento se exige siempre en las tareas
// propias: es la lección de AI-611, donde un spike se planificó como
// desarrollo. El nivel 3 lo elige el humano para no ser el cuello de botella
// (AI-947: 35 minutos para un análisis de 6).
func Required(kind task.Kind, level int) []Gate {
	if kind == task.KindPRReview {
		// El nivel 2 deja mergear lo que la política no escala. El continuo no
		// lo hereda: en él, mergear siempre lo decide una persona.
		if level == 2 {
			return nil
		}
		return []Gate{Merge}
	}
	switch {
	case level <= 0:
		return []Gate{Understanding, Plan, Delivery, Deploy}
	case level == 1:
		return []Gate{Understanding, Plan, Deploy}
	case level >= Continuous:
		// Lo que se puede deshacer no espera a nadie: el PR se revisa antes
		// de mergear. Desplegar sí lo decide siempre una persona.
		return []Gate{Deploy}
	default:
		return []Gate{Understanding}
	}
}

// ForType ajusta las compuertas al tipo de tarea: sin roles que escriban
// código no hay plan que aprobar, y sin release-manager no hay despliegue.
func ForType(c *config.Config, kind task.Kind, taskType string) []Gate {
	tt, ok := c.TaskTypes[taskType]
	level := 0
	if ok {
		level = tt.Autonomy
	}
	required := Required(kind, level)
	if !ok {
		return required
	}
	codes := TypeWritesCode(c, taskType)
	deploys := slices.Contains(tt.Roles, deployRole)
	return slices.DeleteFunc(required, func(g Gate) bool {
		return (g == Plan && !codes) || (g == Deploy && !deploys)
	})
}

// TypeWritesCode indica si un tipo de tarea termina en cambios de código: hay
// PRs que comprobar antes de darla por terminada.
func TypeWritesCode(c *config.Config, taskType string) bool {
	return slices.ContainsFunc(c.TaskTypes[taskType].Roles, func(r string) bool { return writesCode(c.Roles[r].Kind) })
}

// deployRole es el único rol que despliega: sin él en el tipo de tarea no hay
// compuerta deploy, y él no trabaja hasta que el humano la aprueba.
const deployRole = "release-manager"

// writesCode indica si un tipo de rol modifica el repositorio.
func writesCode(kind string) bool { return kind == "implementation" || kind == "test" }

// CheckDelegation valida que el rol pueda trabajar en la tarea ahora.
func CheckDelegation(c *config.Config, kind task.Kind, taskType, roleName string, role config.Role, st Status) error {
	if slices.Contains(c.TriageRoles, roleName) {
		return nil
	}
	if taskType == "" {
		return fmt.Errorf("la tarea no está clasificada: corre sq task classify antes de delegar a %q", roleName)
	}
	tt, err := c.TaskType(taskType)
	if err != nil {
		return err
	}
	if !slices.Contains(tt.Roles, roleName) {
		return fmt.Errorf("el rol %q no trabaja en tareas de tipo %q (roles permitidos: %v)", roleName, taskType, tt.Roles)
	}
	required := ForType(c, kind, taskType)
	if slices.Contains(required, Understanding) && !st.Approved(Understanding) {
		return fmt.Errorf("el humano no ha aprobado el entendimiento de la tarea: propónlo con sq gate propose -gate understanding")
	}
	if writesCode(role.Kind) && slices.Contains(required, Plan) && !st.Approved(Plan) {
		return fmt.Errorf("el rol %q escribe código y el humano no ha aprobado el plan", roleName)
	}
	if roleName == deployRole && slices.Contains(required, Deploy) && !st.Approved(Deploy) {
		return fmt.Errorf("el rol %q despliega y el humano no ha aprobado el despliegue: propónlo con sq gate propose -gate deploy", roleName)
	}
	return nil
}

// CheckMove valida que la tarea pueda pasar al estado to.
func CheckMove(c *config.Config, kind task.Kind, taskType string, to task.State, st Status) error {
	required := ForType(c, kind, taskType)
	need := func(g Gate, why string) error {
		if slices.Contains(required, g) && !st.Approved(g) {
			return fmt.Errorf("para %s hace falta que el humano apruebe la compuerta %q", why, g)
		}
		return nil
	}
	switch {
	case kind == task.KindIssue && (to == task.Planning || to == task.Implementing):
		if taskType == "" {
			return fmt.Errorf("la tarea no está clasificada: corre sq task classify")
		}
		if err := need(Understanding, "planificar o construir"); err != nil {
			return err
		}
		if to == task.Implementing {
			return need(Plan, "empezar a construir")
		}
	case kind == task.KindIssue && (to == task.PROpen || to == task.Done):
		return need(Delivery, "entregar")
	case to == task.Deploying:
		return need(Deploy, "desplegar")
	case kind == task.KindPRReview && to == task.Done:
		return need(Merge, "mergear")
	}
	return nil
}

// Trust resume las decisiones del humano en un tipo de tarea y sugiere su
// nivel de autonomía. Nunca lo cambia solo: el humano edita squadron.yaml.
type Trust struct {
	TaskType       string  `json:"taskType"`
	Level          int     `json:"level"`
	Decisions      int     `json:"decisions"`
	Rejections     int     `json:"rejections"`
	RejectionRate  float64 `json:"rejectionRate"`
	SuggestedLevel int     `json:"suggestedLevel"`
	Reason         string  `json:"reason"`
}

// Umbrales para sugerir un cambio de nivel.
const (
	promoteWindow = 10 // decisiones seguidas sin rechazos para subir
	demoteWindow  = 5  // en las últimas decisiones…
	demoteAfter   = 2  // …tantos rechazos bajan un nivel
)

// Assess calcula la confianza con las decisiones de un tipo, de la más
// antigua a la más reciente (true = aprobada).
func Assess(taskType string, level int, approved []bool) Trust {
	t := Trust{TaskType: taskType, Level: level, Decisions: len(approved), SuggestedLevel: level}
	for _, ok := range approved {
		if !ok {
			t.Rejections++
		}
	}
	if t.Decisions > 0 {
		t.RejectionRate = float64(t.Rejections) / float64(t.Decisions)
	}
	recent := func(n int) (rejected int) {
		for _, ok := range approved[max(0, len(approved)-n):] {
			if !ok {
				rejected++
			}
		}
		return
	}
	switch {
	case level > 0 && recent(demoteWindow) >= demoteAfter:
		t.SuggestedLevel = level - 1
		t.Reason = fmt.Sprintf("%d rechazos en las últimas %d decisiones", recent(demoteWindow), demoteWindow)
	case level < 2 && len(approved) >= promoteWindow && recent(promoteWindow) == 0:
		t.SuggestedLevel = level + 1
		t.Reason = fmt.Sprintf("%d decisiones seguidas aprobadas sin correcciones", promoteWindow)
	default:
		t.Reason = fmt.Sprintf("se mantiene: para subir hacen falta %d aprobaciones seguidas", promoteWindow)
	}
	return t
}
