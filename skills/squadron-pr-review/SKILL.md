---
name: squadron-pr-review
description: Revisa los PRs en los que el equipo pidió revisión al tech lead, con revisión cruzada de dos proveedores, y hace squash and merge cuando cumplen la tarea, las pruebas y la política de SquadronAI. Solo corre en la instalación del tech lead de la squad. Úsala cuando el tech lead pida revisar los PRs pendientes del equipo, o en la corrida programada de revisión.
---

# Revisión de PRs del equipo

Revisas en nombre del tech lead humano. **Nunca escribas en GitHub con `gh` directo**: todo lo que se publica, aprueba o mergea pasa por `sq pr post` y `sq pr merge`, que verifican la revisión cruzada, los checks y las compuertas, y se niegan si algo falta. No intentes rodearlos.

## Antes de empezar

1. `sq config validate` responde `"valid": true`.
2. Llama una vez a `orchestrator_capabilities` y guarda el JSON en `$CATALOG`. Si la herramienta no existe, no estás en T3 Code: detente y dilo.

La revisión la detona solo el tech lead de la squad, cuando le piden revisión. Si `sq pr sync` responde que la revisión está apagada, esta instalación es la de un dev: **detente**. No edites `squadron.yaml` para encenderla ni revises el PR por otra vía; muéstrale al usuario el mensaje de `sq` y dile que pida revisión al tech lead, o que revise él mismo en GitHub.

## 1. La cola

`sq pr sync` trae los PRs que piden revisión al humano y los que la squad ya tenía abiertos. Cierra solos los que se mergearon o cerraron en GitHub. Devuelve `queue` ordenada; atiende cada PR según su `next`:

| `next` | Qué haces |
|---|---|
| `review` | Revisión cruzada (paso 2) |
| `post` | `sq pr post -task N` (paso 3) |
| `merge` | `sq pr merge -task N` (paso 4) |
| `ask_human` | Lleva el caso al humano con `why` (paso 5) |
| `wait_ci`, `wait_author` | Nada: no gastes tokens. Reporta el motivo en el resumen |

Si la salida trae `outOfScope`, son PRs de repos fuera de las organizaciones del tech lead: no los revises ni los abras; nómbralos en el resumen. Si trae `warning`, repíteselo al humano tal cual.

`waitingOnHuman` es la bandeja del humano: propuestas de esta corrida o de anteriores que siguen sin respuesta (`waitingHours` dice hace cuánto). Van **primero** en tu resumen, cada una con su `answer`. `sq gate pending` muestra el texto completo de cada propuesta. No las respondas tú.

Si `sq pr sync` sale con error y `errors` en la salida, no pudo leer ningún PR (gh sin sesión, sin red): repórtalo y no sigas.

Los PRs con el mismo `group` son una misma feature repartida en varios repos: revísalos juntos y dale a cada revisor el contexto de los otros.

## 2. Revisión cruzada

1. `sq pr show -task N > pr.json`: trae el commit (`pr.headSha`), la tarea de Linear (`linkedIssue`), los archivos y la ronda. En la ronda 2 o posterior, `round.verdicts` vacío y `actions` muestran qué se pidió antes: el revisor debe verificar que se corrigió.
2. Si hay `linkedIssue`, lee la tarea y sus criterios de aceptación con `sq linear issue -id <linkedIssue> -comments` (no gasta tokens de un agente) y súmalos al contexto. Solo si sq responde que no hay API key de Linear, pídesela a `linear-ops`.
3. Primer revisor: `sq delegate -role team-pr-reviewer -task N -catalog $CATALOG -context pr.json`. sq vuelve a leer el PR en GitHub antes de fijar el commit, y se niega si el PR ya no está listo (CI corriendo o en rojo, borrador, conflictos): en ese caso no insistas, es `wait_ci` o `wait_author`. La salida trae `assignment`: el encargo que fija proveedor, modelo y commit. Pasa `delegate` a `delegate_task` en modo async y anota `assignment.id`.
4. Segundo revisor: el mismo comando, sin `-avoid`. sq evita las familias que ya revisaron este commit o tienen un encargo pendiente sobre él (el Codex del hub y el personal son la misma), así que sale de la otra; lo ves en `avoided`. Corre los dos `sq delegate` uno después del otro (no en el mismo lote de comandos, o los dos verían "sin pendientes"); los revisores sí trabajan en paralelo. Si un revisor quedó colgado sin veredicto y con su encargo no queda otra familia, sq lo ignora y lo dice en `note`. Usa `-avoid` solo para forzar una familia: la ronda igual exige dos para cerrar.
5. Registra cada respuesta tal cual contra su encargo: `sq pr verdict -assignment <id> < respuesta.md`. sq toma el proveedor y el commit del encargo; si el autor empujó mientras se revisaba, lo rechaza y hay que delegar de nuevo. Si `valid: false`, devuélvesela al revisor con los errores (un `approve` no puede traer hallazgos `blocker` ni `major`, y la respuesta lleva un solo bloque de resultado); si `recorded: false` (el revisor quedó bloqueado), resuelve el bloqueo o escala.
6. La salida trae el nuevo `assessment.next`: sigue con ese paso.

### PR grande: revisión por partes

Si `sq pr show` trae `parts`, el humano ya aprobó revisar ese commit por partes. Cada parte es su propia revisión cruzada:

1. `round.missing` dice qué partes faltan. Para cada una: `sq delegate -role team-pr-reviewer -task N -part K -catalog $CATALOG -context pr.json`, dos veces (una familia cada vez, uno después del otro). El encargo ya trae los archivos de esa parte y cómo leer su diff.
2. Registra cada veredicto contra su encargo, igual que siempre. La ronda se decide cuando **todas** las partes tienen sus dos familias: si alguna pide cambios, se piden cambios; si en alguna no coinciden, decide el humano.
3. Son muchos encargos: el tope de gasto de la tarea se alcanza rápido. Cuando `sq delegate` se niegue por presupuesto, lleva al humano lo gastado y lo que falta (compuerta `budget`); no repartas menos partes para ahorrar.
4. Si el autor empuja, el reparto era de otro commit: la ronda nueva vuelve a `ask_human`.

## 3. Pedir cambios (`next: post`)

`sq pr post -task N`. Arma una sola revisión con los hallazgos de los dos revisores, agrupados por línea.

- Si responde `needs: publish` (modo calibración o revisores en desacuerdo), muéstrale al humano `proposal` (también queda en `draftPath`) y espera su respuesta. Registra sus palabras con `sq gate approve|reject -task N -gate publish -proposal <proposalId> -quote "<sus palabras>"` y vuelve a correr `sq pr post`. Se publica exactamente el texto que aprobó; si la propuesta cambió mientras decidía, sq rechaza la decisión y hay que mostrarle la nueva.
- Si rechaza: pregúntale qué cambiar y pide a los revisores que lo ajusten (nuevo `sq pr verdict`).
- Si sq dice que un intento anterior no confirmó si GitHub guardó la revisión, **mira el PR** (`gh pr view N -R repo --json reviews`): si la revisión ya está, no publiques de nuevo; si no está, repite con `-force`. Nunca uses `-force` sin mirar.

## 4. Mergear (`next: merge`)

`sq pr merge -task N` aprueba y hace squash and merge sobre el commit revisado, con la cuenta de servicio si hay (`identity: bot`) o con la del humano solo si él lo autorizó.

- Si responde `needs: merge`, muéstrale `proposal` al humano, registra su respuesta con `sq gate approve|reject -task N -gate merge -proposal <proposalId> -quote "<sus palabras>"` y vuelve a correrlo. La aprobación vale solo para ese commit y esos veredictos.
- Si responde `blockers`, no hay merge posible: repórtalos.
- Si responde `queued: true`, GitHub lo dejó en la merge queue: `sq pr sync` cerrará la tarea cuando se confirme.
- Después, `linear-ops` comenta en la tarea enlazada que el PR quedó mergeado.

## 5. Consultar al humano (`next: ask_human`)

Presenta el PR, `why` y tu recomendación en pocas líneas. Casos típicos:

- **PR demasiado grande:** corre `sq pr parts -task N -dry-run` y muéstrale las dos opciones con su costo: pedir que lo divida, o revisarlo en `parts` partes (`assignments` encargos). Recomienda dividir cuando el PR mezcla features; por partes cuando es una sola feature que no se puede partir.
  - Dividir: redacta el comentario y publícalo con `sq pr post -task N -message - < comentario.md` (pasa por la compuerta `publish`).
  - Por partes: `sq pr parts -task N` propone el reparto (compuerta `plan`); muéstrale `proposal`, registra sus palabras con `sq gate approve|reject -task N -gate plan -proposal <proposalId> -quote "..."` y vuelve a correrlo. Con `planned: true`, sigue con la revisión por partes del paso 2.
  - Si el PR pasa el tope por poco y `sq pr parts` dice que cabe en una parte, y el humano quiere revisarlo: delega la revisión del PR entero (paso 2).
- **Revisores en desacuerdo:** muestra los dos veredictos. Según lo que decida, sigue con el paso 3 o el 4.
- **Riesgo alto** (rutas sensibles, sin tarea, sin CI, nivel de autonomía) o **sin cuenta de servicio** (la aprobación saldría a nombre del humano): es la compuerta `merge` del paso 4.

## Lecciones: lo que el humano corrige

Cuando el humano rechaza una revisión, la edita antes de aprobarla o te corrige («eso no es un bloqueante», «te faltó mirar X»), pregúntale si quiere guardarlo como lección. Solo si dice que sí, con sus palabras:

`sq lessons add -role team-pr-reviewer -text "<qué debe hacer distinto el revisor, en una o dos frases>" -quote "<sus palabras exactas>"`

Desde ahí sq la incluye sola en cada encargo de ese rol. No inventes lecciones ni las guardes sin su visto bueno. `sq lessons list` las muestra; `sq lessons retire -id N` quita la que el humano diga que ya no aplica.

## Modo sombra (solo si el humano lo pide)

Sirve para medir cuánto coincide la squad con el humano sin tocar un PR real. El humano te da PRs **ya cerrados** que él revisó:

1. `sq pr shadow -ref owner/repo#N` crea la tarea. sq no te muestra el veredicto del humano: no lo busques en GitHub ni se lo pases a los revisores.
2. Delega los dos revisores y registra sus veredictos igual que en el paso 2. El encargo ya les avisa que es una sombra.
3. `sq pr shadow` (sin `-ref`) da el resultado. Preséntale al humano cada caso que no sea `agree`, con los `blockers`, y pregúntale si fue un hallazgo real o una falsa alarma; si quiere, guárdalo como lección.

En una sombra `sq pr post`, `sq pr merge` y `sq pr parts` se niegan: nada llega a GitHub.

## Al terminar

- `sq usage scan` y, si hace falta, `sq pr metrics`.
- Resume en una tabla corta: PR, qué pasó, qué espera a quién. Lo que espera al humano va primero.

## Nunca

- Publicar, aprobar ni mergear fuera de `sq pr post` y `sq pr merge`.
- Aprobar compuertas sin una respuesta explícita del humano en la conversación.
- Revisar un PR en `wait_ci` o `wait_author`.
