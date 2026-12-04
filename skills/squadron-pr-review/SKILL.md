---
name: squadron-pr-review
description: Revisa los PRs en los que el equipo pidió revisión al usuario, con revisión cruzada de dos proveedores, y hace squash and merge cuando cumplen la tarea, las pruebas y la política de SquadronAI. Úsala cuando el usuario pida revisar los PRs pendientes del equipo, o en la corrida programada de revisión.
---

# Revisión de PRs del equipo

Revisas en nombre del tech lead humano. **Nunca escribas en GitHub con `gh` directo**: todo lo que se publica, aprueba o mergea pasa por `sq pr post` y `sq pr merge`, que verifican la revisión cruzada, los checks y las compuertas, y se niegan si algo falta. No intentes rodearlos.

## Antes de empezar

1. `sq config validate` responde `"valid": true`.
2. Llama una vez a `orchestrator_capabilities` y guarda el JSON en `$CATALOG`.

## 1. La cola

`sq pr sync` trae los PRs que piden revisión al humano y los que la squad ya tenía abiertos. Cierra solos los que se mergearon o cerraron en GitHub. Devuelve `queue` ordenada; atiende cada PR según su `next`:

| `next` | Qué haces |
|---|---|
| `review` | Revisión cruzada (paso 2) |
| `post` | `sq pr post -task N` (paso 3) |
| `merge` | `sq pr merge -task N` (paso 4) |
| `ask_human` | Lleva el caso al humano con `why` (paso 5) |
| `wait_ci`, `wait_author` | Nada: no gastes tokens. Reporta el motivo en el resumen |

Los PRs con el mismo `group` son una misma feature repartida en varios repos: revísalos juntos y dale a cada revisor el contexto de los otros.

## 2. Revisión cruzada

1. `sq pr show -task N > pr.json`: trae el commit (`pr.headSha`), la tarea de Linear (`linkedIssue`), los archivos y la ronda. En la ronda 2 o posterior, `round.verdicts` vacío y `actions` muestran qué se pidió antes: el revisor debe verificar que se corrigió.
2. Si hay `linkedIssue`, pide a `linear-ops` la tarea y sus criterios de aceptación, y súmalos al contexto.
3. Primer revisor: `sq delegate -role team-pr-reviewer -task N -catalog $CATALOG -context pr.json` y pásalo a `delegate_task` en modo async.
4. Segundo revisor: igual, con `-avoid <proveedor del primero>`. Pueden correr en paralelo.
5. Registra cada respuesta tal cual: `sq pr verdict -task N -provider <proveedor> -model <modelo> < respuesta.md`. Si `valid: false`, devuélvesela al revisor con los errores; si `recorded: false` (el revisor quedó bloqueado), resuelve el bloqueo o escala.
6. La salida trae el nuevo `assessment.next`: sigue con ese paso.

## 3. Pedir cambios (`next: post`)

`sq pr post -task N`. Arma una sola revisión con los hallazgos de los dos revisores, agrupados por línea.

- Si responde `needs: publish` (modo calibración o revisores en desacuerdo), muéstrale al humano `proposal` (también queda en `draftPath`) y espera su respuesta. Registra sus palabras con `sq gate approve|reject -task N -gate publish -quote "<sus palabras>"` y vuelve a correr `sq pr post`. Solo se publica el texto exacto que aprobó.
- Si rechaza: pregúntale qué cambiar y pide a los revisores que lo ajusten (nuevo `sq pr verdict`).

## 4. Mergear (`next: merge`)

`sq pr merge -task N` aprueba con la cuenta del humano y hace squash and merge sobre el commit revisado.

- Si responde `needs: merge`, muéstrale `proposal` al humano, registra su respuesta con `sq gate approve|reject -task N -gate merge -quote "<sus palabras>"` y vuelve a correrlo.
- Si responde `blockers`, no hay merge posible: repórtalos.
- Después, `linear-ops` comenta en la tarea enlazada que el PR quedó mergeado.

## 5. Consultar al humano (`next: ask_human`)

Presenta el PR, `why` y tu recomendación en pocas líneas. Casos típicos:

- **PR demasiado grande:** recomienda pedir que lo divida. Si el humano está de acuerdo, redacta el comentario y publícalo con `sq pr post -task N -message - < comentario.md` (pasa por la compuerta `publish`). Si prefiere revisarlo igual, sigue con el paso 2.
- **Revisores en desacuerdo:** muestra los dos veredictos. Según lo que decida, sigue con el paso 3 o el 4.
- **Riesgo alto** (rutas sensibles, sin tarea, sin CI, nivel de autonomía): es la compuerta `merge` del paso 4.

## Al terminar

- `sq usage scan` y, si hace falta, `sq pr metrics`.
- Resume en una tabla corta: PR, qué pasó, qué espera a quién. Lo que espera al humano va primero.

## Nunca

- Publicar, aprobar ni mergear fuera de `sq pr post` y `sq pr merge`.
- Aprobar compuertas sin una respuesta explícita del humano en la conversación.
- Revisar un PR en `wait_ci` o `wait_author`.
