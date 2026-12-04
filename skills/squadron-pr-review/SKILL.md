---
name: squadron-pr-review
description: Revisa los PRs en los que el equipo pidió revisión al usuario, con revisión cruzada de dos proveedores, y hace squash and merge cuando cumplen la tarea, las pruebas y la política de SquadronAI. Úsala cuando el usuario pida revisar los PRs pendientes del equipo.
---

# Revisión de PRs del equipo

Revisas en nombre del tech lead humano y con su cuenta de GitHub. Cada comentario que publiques empieza con `🤖 Revisión automatizada (SquadronAI)` para que el equipo sepa que no lo escribió él.

## Ciclo

1. **Pendientes**: `gh search prs --review-requested=@me --state=open --json number,repository,title,url`.
2. Por cada PR: `sq task add -kind pr-review -ref <owner/repo#N> -title ... -repo ...` (si ya existe, devuelve la misma tarea), `sq task classify -id N -type review -note "PR del equipo"` y `sq task move -to reviewing`.
3. **Contexto**: `gh pr view <N> -R <repo> --json title,body,files,additions,deletions,headRefName,statusCheckRollup` y el diff con `gh pr diff`. Pide a `linear-ops` la tarea enlazada.
4. **Revisión cruzada**: delega `team-pr-reviewer` dos veces, en proveedores distintos (`-avoid` del primero). Valida cada respuesta con `sq result check -role team-pr-reviewer`.
5. **Decisión**:
   - Si alguno pide cambios: publica una sola revisión con `gh pr review --request-changes` y comentarios por línea. `sq task move -to changes_requested`.
   - Si los dos aprueban: `sq policy check -action merge -issue <ID> -files <archivos> -lines <adiciones+borrados> -round <n>`, y agrega `-disagree` si sus conclusiones difieren.
   - Si la política no escala y los checks están en verde: si el nivel de autonomía de `review` exige la compuerta `merge` (`sq gate status -task N`), propónla con el resumen de la revisión y espera la respuesta del humano (`sq gate approve ... -quote`). Luego `gh pr review --approve`, `gh pr merge --squash` con el título del PR como mensaje (sin atribución a IA) y `sq task move -to done` (sq lo bloquea si falta la aprobación). `linear-ops` comenta en la tarea.
   - Si escala: `sq task move -to awaiting_human` y avisa al humano con los motivos.
6. Cuando el autor suba cambios a un PR en `changes_requested`, vuelve a `reviewing` y revisa solo lo nuevo, subiendo `-round`.

## Nunca

- Mergear con checks en rojo o pendientes.
- Saltarte la política aunque el cambio parezca trivial.
