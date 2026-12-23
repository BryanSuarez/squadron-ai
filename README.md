# SquadronAI

> Build once, code forever.

Un escuadrón de agentes de IA especializados que trabaja como un equipo de
desarrollo: toma la tarea que te asignan en Linear, la analiza, planifica,
delega el código a especialistas, hace QA, abre el PR y despliega. También
revisa y mergea los PRs que tu equipo te pide revisar. Tú quedas como el
humano en el circuito: solo te consulta para decisiones críticas o para
discutir un tema.

## Cómo funciona

```
Linear / GitHub ──► Tech lead (agente) ──► especialistas (Claude, Codex, …)
                        │      ▲
                        ▼      │ JSON
                       sq  (este repo, Go)
                 estado · política · modelos
```

- **T3 Code es el motor**: ejecuta los agentes, los aísla en worktrees y
  delega entre proveedores (`delegate_task`).
- **El tech lead es un agente** con un modelo de alto razonamiento. Decide qué
  especialistas usar en cada tarea y les delega el trabajo.
- **`sq` es la columna vertebral determinista**: lo que no debe depender del
  criterio de un modelo. Guarda el estado de cada tarea (se puede retomar si
  algo se cae), valida el flujo, resuelve qué modelo usa cada rol y aplica la
  política de cuándo consultar al humano.

### Modelos sin atarse a un proveedor

Los roles piden un **perfil** (`reasoning-high`, `code`, `fast`…), no un
modelo. Cada perfil es una lista de candidatos en orden; `sq` usa el primero
que T3 tenga habilitado. Agregar un proveedor = habilitarlo en T3 + una línea
en `squadron.yaml`.

Un candidato nombra un **driver** de T3 (`claudeAgent`, `codex`), no una
cuenta: vale para tu cuenta personal y para el hub, así que el mismo archivo
sirve en la máquina de cada dev. `prefer_providers` decide qué instancia va
primero (por defecto el hub: `claudeHub`, `codexHub`). Para fijar una
instancia, escribe su nombre (`claudeHub/claude-opus-5-5`).

```sh
# El tech lead le pasa a sq el catálogo de orchestrator_capabilities de T3
sq models resolve -role developer < catalogo.json
# → {"target": {"providerInstanceId": "codexHub", "model": "gpt-6.2-sol", ...}, "family": "codex"}

# Revisión cruzada: nunca la misma familia que escribió el código. Evitar
# codexHub evita también tu Codex personal.
sq models resolve -role reviewer -avoid codexHub < catalogo.json
```

Dentro de una tarea no hace falta `-avoid`: `sq delegate` registra a quién
encargó cada rol, y el `reviewer` evita solo las familias que hicieron los
encargos de los roles que revisa (`checks`). En los PRs del equipo, el segundo
revisor sale solo de la familia que no revisó todavía.

### El escuadrón

| Área | Roles |
|---|---|
| Mando | tech-lead, product-analyst, architect, planner, critic, linear-ops |
| Construcción | code-explorer, developer, test-engineer |
| Calidad | reviewer, security, data-specialist, data-analyst, browser-qa, performance |
| Entrega | release-manager, post-deploy-watcher, documenter, bug-triage |
| Equipo | team-pr-reviewer, mentor, knowledge-curator |

Detalle de cada uno en [`squadron.example.yaml`](squadron.example.yaml).

### Cuándo te consulta

`sq policy check` decide con reglas, no con criterio del modelo: despliegues a
entornos protegidos, planes de tareas grandes, cambios irreversibles, rutas
sensibles (migraciones, infra, secretos), PRs muy grandes o sin tarea, gasto
sobre el tope, demasiadas rondas de revisión o desacuerdo entre revisores.

El tope de gasto se mide en tokens (`policy.task_budget_tokens`, 2 M por
tarea por defecto) y no necesita precios. `sq delegate` lee los registros de
los agentes antes de cada encargo y, si la tarea pasó el tope, no delega más
hasta que apruebes la compuerta `budget`; cada aprobación suma otro tope.

```sh
sq policy check -action merge -issue AI-12 -lines 120 -files src/a.go,db/migrations/002.sql
# → {"escalate": true, "reasons": ["toca rutas sensibles: db/migrations/002.sql"]}
```

## Instalación

Sin Go, con el binario publicado: sigue [`docs/equipo.md`](docs/equipo.md#instalación-5-minutos).
Funciona en macOS y Linux (arm64 y amd64) y verifica la atestación de
procedencia antes de instalar. Después, `sq doctor` revisa la instalación y
dice cómo arreglar lo que falte.

| Instalaste con | Para actualizar |
|---|---|
| El binario publicado | `sq update` (verifica checksum y atestación) |
| `make install` desde el código | `git pull && make install && sq skills install` |

`~/.squadron/squadron.yaml` guarda solo lo que cambias (`sq config init` lo
crea): se aplica sobre [`squadron.example.yaml`](squadron.example.yaml), que
viaja dentro de `sq`.

El estado vive en `~/.squadron/squadron.db` (SQLite).

## Comandos

```
sq help [comando]                              ayuda general, de un grupo o de un comando (también -h)
sq doctor [-catalog F]                         revisa la instalación; con el catálogo de T3, también los modelos
sq update [-check]                             última versión publicada
sq config init | show | validate
sq roles list                                  el escuadrón y sus instrucciones
sq start -ref AI-123                           toma una tarea de Linear: todo el contexto en una llamada
sq progress                                    en qué paso va una tarea: un comentario vivo en Linear
sq criteria set | show                         criterios de aceptación y cuáles comprobó el otro proveedor
sq brief                                       encargo completo para el otro proveedor: segundo análisis o revisión
sq review add                                  revisión de otro proveedor sobre el trabajo propio
sq repo list | prepare                         tus clones, y una copia de trabajo por tarea y repo
sq models resolve -role R [-avoid P]
sq delegate -role R -catalog F [-task N] [-context F|-]
                                               encargo listo para delegate_task
sq result check -role R < respuesta.md         valida la respuesta de un agente
sq policy check -action plan|merge|deploy [...]
sq repo clean [-task N] [-dry-run]             copias de trabajo de las tareas cerradas: borra solo lo que no pierde nada
sq task add | list | show | classify | move
sq step add
sq gate propose | approve | reject | status | pending
                                               compuertas humanas y bandeja de lo que te espera
sq trust                                       confianza y nivel de autonomía sugerido
sq lessons add | list | retire                 lo que corregiste y la squad debe recordar
sq usage scan | report                         tokens y minutos por tarea, rol y modelo
sq skills install [-only NOMBRE]               skills para Claude y Codex
sq templates export [-dir D]                   plantilla de PR, workflow y script del barrido
sq pr sync | show | parts | verdict | post | merge | metrics | shadow
                                               revisión de los PRs del equipo
sq linear issue | mine | sweep | finish        Linear directo con tu API key: leer tareas y cerrarlas con un resumen
sq backup [-keep 14]                           copia consistente de la base
sq clean [-older 720h]                         borra encargos y borradores viejos
```

### Revisión de los PRs del equipo

Cualquier dev usa `sq` para sus tareas y sus PRs; la revisión la detona solo
el tech lead de la squad, cuando le piden revisión. Por eso viene apagada y
la enciende él en su `squadron.yaml` (`review.enabled: true` y
`review.orgs`, o `sq config init -tech-lead -orgs tu-org`): en la máquina de
un dev `sq pr` no revisa nada, y la del tech lead solo lee los PRs de sus
organizaciones.

`sq pr sync` arma la cola de PRs que piden tu revisión y dice qué sigue con
cada uno. Dos revisores de proveedores distintos dan su veredicto
(`sq pr verdict`) y `sq` decide: pedir cambios (`sq pr post`), mergear
(`sq pr merge`), esperar al autor o al CI, o consultarte. Ningún modelo
publica ni mergea por su cuenta: `sq` se niega sin revisión cruzada del commit
actual, con checks en rojo o sin tu aprobación cuando la política la exige.
Detalle en [`docs/revision-prs.md`](docs/revision-prs.md). Para el equipo:
[`docs/equipo.md`](docs/equipo.md).

### Cómo delega el tech lead

1. `sq delegate` elige el modelo del rol, decide si trabaja en un worktree
   propio y arma el encargo completo: instrucciones del rol
   ([`roles/`](roles)), la tarea, el contexto y el contrato de respuesta
   ([`contracts/`](contracts)). El tech lead pasa `delegate` tal cual a
   `delegate_task`.
2. Cada agente termina con un bloque JSON. `sq result check` lo valida y, si
   es un plan, devuelve las oleadas de subtareas que pueden ir en paralelo.
   Una respuesta que no cumple vuelve al agente con los errores.

Las instrucciones de un rol se ajustan sin recompilar creando
`~/.squadron/roles/<rol>.md`.

### Herramientas por proveedor

Algunos roles necesitan una herramienta que solo tiene un proveedor. Linear,
por ejemplo, está conectado en Codex:

```yaml
provider_tools:
  codex: [linear]
roles:
  linear-ops:
    requires: [linear]   # siempre corre en un proveedor con Linear
```

`sq help` muestra todas las opciones. Todas las salidas son JSON.

## Estado

**Fase 1 — cimientos (hecho):** configuración, resolución de modelos,
política, ciclo de vida de tareas y estado en SQLite.

**Fase 2 — roles y contratos (hecho):** instrucciones de los 22 roles,
contratos de respuesta validados, encargos listos para `delegate_task`,
herramientas por proveedor y skills (`squadron-tech-lead`,
`squadron-pr-review`, `preparar-pr`).

**Fase 3 — confianza y eficiencia (hecho):**

- **Tipo de entregable** (`sq task classify`): report, code, bug, config o
  review. El tipo decide qué roles pueden trabajar; `sq` bloquea el resto (un
  spike no puede llegar a un desarrollador).
- **Compuertas humanas** (`sq gate propose | approve | reject`): el
  entendimiento de la tarea se aprueba siempre antes de construir; plan,
  entrega, merge y despliegue según el nivel. Cada decisión guarda las palabras
  del humano.
- **Niveles de autonomía** por tipo (0 copiloto, 1 supervisado, 2 autónomo) y
  `sq trust`, que sugiere subir o bajar el nivel según las correcciones
  registradas. Nunca cambia el nivel solo.
- **Linear directo** (`sq linear issue | mine | sweep`): lee tareas con tu API
  key personal sin gastar tokens de un agente; `sweep` dice qué tickets tuyos
  son nuevos para la squad y [`templates/t3/sq-barrido`](templates/t3/sq-barrido)
  solo despierta a T3 cuando los hay.
- **Consumo real** (`sq usage scan | report`): tokens y minutos por tarea, rol
  y modelo, leídos de los registros de Claude Code y Codex.
- **Encargos en archivo**: `sq delegate` deja el encargo en
  `~/.squadron/briefs/` y el agente recibe un puntero corto; `-effort` ajusta el
  razonamiento al tamaño de la tarea.

Limitación conocida: las aprobaciones las registra el tech lead con la cita
del humano; `sq` no puede distinguir quién ejecutó el comando.

**Fase 4 — revisión de los PRs del equipo (hecho):**

- **Cola** (`sq pr sync`): los PRs que piden tu revisión más los que la squad
  ya seguía, con la tarea de Linear encontrada, el estado del CI, el riesgo y
  el próximo paso. Agrupa la misma feature repartida en varios repos y cierra
  sola los PRs que se mergearon fuera.
- **Revisión cruzada por rondas** (`sq pr verdict`): una ronda es un commit;
  hacen falta dos proveedores distintos y un commit nuevo abre otra ronda.
- **Publicar y mergear con reglas** (`sq pr post`, `sq pr merge`): una sola
  revisión con los hallazgos agrupados por línea; approve + squash and merge
  sobre el commit revisado. Se niega con checks en rojo, conflictos o sin
  revisión cruzada.
- **Modo calibración**: cada revisión te llega como borrador y se publica solo
  el texto que apruebes (compuerta `publish`).
- **Tope de gasto en tokens** que frena `sq delegate` sin necesidad de
  precios; con `pricing`, también en dólares. **Métricas**
  (`sq pr metrics`) de cuánto te libera la squad.
- **Kit para el equipo**: `preparar-pr` instalable en cada repo
  (`sq skills install -only`), plantilla de PR y primera revisión IA en CI
  ([`templates/github`](templates/github)).

**Robustez para cualquier squad (hecho):** familias de proveedor (el hub y tu
cuenta son un mismo lado en la revisión cruzada), tope de gasto en tokens,
revisión cruzada automática dentro de cada tarea, Linear directo con
`sq linear`, aprobación en GitHub solo con cuenta de servicio o con tu
autorización, `sq config init -teams` y base privada (permisos 600). La
revisión de PRs solo corre en la instalación del tech lead
(`review.enabled`).

**Operación y aprendizaje (hecho):**

- **Bandeja** (`sq gate pending`): todo lo que espera tu decisión, en un solo
  lugar, con lo más viejo primero.
- **PRs grandes por partes** (`sq pr parts`): reparte un PR que pasa el tope
  en partes que un revisor puede leer enteras; cada parte la revisan dos
  proveedores y el reparto lo apruebas tú.
- **Modo sombra** (`sq pr shadow`): la squad revisa un PR ya cerrado sin
  publicar nada y `sq` compara su veredicto con el tuyo. Sirve para medir
  cuánto coincide contigo antes de darle más autonomía.
- **Lecciones** (`sq lessons add`): una corrección tuya queda guardada con
  tus palabras y viaja en cada encargo de ese rol.
- **Costo completo**: el tope de gasto cuenta también el hilo que orquesta la
  tarea, no solo a los especialistas.
- **Respaldo** (`sq backup`) de la base, copia automática antes de cada
  migración y `sq clean` para los encargos viejos.
- **Diagnóstico** (`sq doctor -catalog`): dice, con el catálogo de tu T3 a la
  vista, si hay dos familias de proveedor y un modelo para cada rol.
- **Robustez**: varios `sq` a la vez sin perder datos, publicaciones que no
  se repiten si GitHub responde a medias y errores de uso con una pista de
  ayuda.

**Modo continuo (hecho):** mueves tu tarea a In Progress y un solo agente la
resuelve en bucle —leer, construir, probar, corregir— hasta dejar los PRs en
verde, el resumen comentado y la tarea en terminada (skill `squadron-loop`,
nivel de autonomía 3). Dos modelos de proveedores distintos analizan la tarea a
la vez, y `sq` no la deja cerrar si el otro no aprobó el último commit. Un
comentario en Linear dice siempre en qué paso va. Los criterios de
aceptación mandan: si queda uno sin comprobar, no se cierra. Si falta una
respuesta, pregunta en el hilo de T3 Code. Varias tareas avanzan a la vez, cada una en sus propias copias
de trabajo. Mergear y desplegar lo decide una persona.

Siguiente:

5. Despliegue, vigilancia posterior y métricas por modelo y rol.
6. Servidor MCP para usar `sq` desde cualquier cliente.

## Desarrollo

```sh
make check   # gofmt, go vet y pruebas
```

Cómo contribuir: [`CONTRIBUTING.md`](CONTRIBUTING.md). Cambios de cada
versión: [`CHANGELOG.md`](CHANGELOG.md). Preguntas frecuentes:
[`docs/faq.md`](docs/faq.md). Para reportar un problema de seguridad:
[`SECURITY.md`](SECURITY.md).

Si estás aprendiendo Go con este repo, empieza por
[`docs/aprender-go.md`](docs/aprender-go.md).
