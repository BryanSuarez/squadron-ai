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

```sh
# El tech lead le pasa a sq el catálogo de orchestrator_capabilities de T3
sq models resolve -role developer < catalogo.json
# → {"target": {"providerInstanceId": "codex", "model": "gpt-6.2-sol", ...}}

# Revisión cruzada: nunca el mismo proveedor que escribió el código
sq models resolve -role reviewer -avoid codex < catalogo.json
```

### El escuadrón

| Área | Roles |
|---|---|
| Mando | tech-lead, product-analyst, architect, planner, critic |
| Construcción | code-explorer, developer, test-engineer |
| Calidad | reviewer, security, data-specialist, browser-qa, performance |
| Entrega | release-manager, post-deploy-watcher, documenter, bug-triage |
| Equipo | team-pr-reviewer, mentor, knowledge-curator |

Detalle de cada uno en [`squadron.example.yaml`](squadron.example.yaml).

### Cuándo te consulta

`sq policy check` decide con reglas, no con criterio del modelo: despliegues a
entornos protegidos, planes de tareas grandes, cambios irreversibles, rutas
sensibles (migraciones, infra, secretos), PRs muy grandes o sin tarea, gasto
sobre el tope, demasiadas rondas de revisión o desacuerdo entre revisores.

```sh
sq policy check -action merge -issue AI-12 -lines 120 -files src/a.go,db/migrations/002.sql
# → {"escalate": true, "reasons": ["toca rutas sensibles: db/migrations/002.sql"]}
```

## Instalación

```sh
make install                      # compila e instala sq en $GOPATH/bin
mkdir -p ~/.squadron
cp squadron.example.yaml ~/.squadron/squadron.yaml
sq config validate
```

El estado vive en `~/.squadron/squadron.db` (SQLite).

## Comandos

```
sq config validate
sq models resolve -role R [-avoid P]
sq policy check -action plan|merge|deploy [...]
sq task add | list | show | move
sq step add
```

`sq help` muestra todas las opciones. Todas las salidas son JSON.

## Estado

**Fase 1 — cimientos (hecho):** configuración, resolución de modelos,
política, ciclo de vida de tareas y estado en SQLite.

Siguiente:

2. Prompts de cada rol y skills compartidas por Claude y Codex.
3. Flujo de tareas de Linear hasta el PR.
4. Revisión y squash and merge de los PRs del equipo.
5. Despliegue, vigilancia posterior y métricas por modelo y rol.
6. Servidor MCP para usar `sq` desde cualquier cliente.

## Desarrollo

```sh
make check   # gofmt, go vet y pruebas
```

Si estás aprendiendo Go con este repo, empieza por
[`docs/aprender-go.md`](docs/aprender-go.md).
