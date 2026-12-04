# Revisión de los PRs del equipo

Objetivo: que el tech lead deje de ser el paso obligatorio de cada PR. La
squad revisa con dos modelos de proveedores distintos, pide los cambios y
mergea lo que no tiene riesgo. Al humano solo le llega lo que necesita su
criterio.

## El flujo

```
dev: preparar-pr ─► PR listo, con la tarea de Linear, pide revisión al tech lead
                         │
   capa 1 (cada repo) ── CI + primera revisión IA en minutos (templates/github)
                         │
   capa 2 (SquadronAI) ─ sq pr sync ─► cola ordenada por next
                         │
      review ─► 2 × team-pr-reviewer (Claude + Codex) ─► sq pr verdict
      post   ─► sq pr post  ─► [compuerta publish] ─► REQUEST_CHANGES en GitHub
      merge  ─► sq pr merge ─► [compuerta merge]   ─► approve + squash and merge
      ask_human ─► el humano decide (PR gigante, desacuerdo, riesgo alto)
      wait_ci / wait_author ─► nada: no se gastan tokens
```

## Qué garantiza `sq` (no depende del modelo)

| Regla | Dónde |
|---|---|
| Nada se publica, aprueba ni mergea sin pasar por `sq pr post` o `sq pr merge` | skill + rol |
| Un veredicto solo cuenta contra un **encargo** que sq creó al delegar: proveedor, modelo y commit salen del encargo; un resultado sobre un commit viejo se rechaza | `prVerdict` |
| Hacen falta veredictos de **dos proveedores distintos** sobre el **mismo commit** | `review.RoundFor` |
| Un commit nuevo abre otra ronda: una aprobación vieja no sirve para mergear | `review.MergeCheck` |
| No se publica ni se mergea con checks en rojo o en curso, conflictos o en borrador | `review.Preconditions` |
| Cada decisión del humano queda atada al id de la propuesta que vio; si cambió, se rechaza | `store.DecideGate` |
| Las decisiones se toman con la lectura de GitHub de ese momento, no con la foto de un sync | `refresh` |
| La aprobación en GitHub va atada al commit revisado (`commit_id`) | `github.Approve` |
| Un merge que GitHub deja en cola no cuenta hasta que GitHub lo confirma | `prMerge`, `syncOne` |
| Un repo sin checks de CI no se mergea sin humano (salvo `allow_no_checks`) | `review.Risk` |
| Rutas sensibles, PR sin tarea, más de 800 líneas, desacuerdo, más de 3 rondas o gasto sobre el tope → decide el humano | `policy` |
| En calibración se publica **solo el texto exacto** que aprobó el humano, sin comentarios por línea que no vio | `awaitPublish`, `prPost` |
| La aprobación de merge es sobre un briefing que nombra el commit y los veredictos: si algo cambia, hay que aprobar de nuevo | `review.Briefing` |
| El merge usa `--match-head-commit`: si alguien empuja en medio, GitHub lo rechaza | `github.Merge` |
| Un PR de más de 800 líneas sin revisar va al humano **antes** de gastar en revisores | `review.Assess` |

## Comandos

```sh
sq pr sync                       # la cola: qué sigue con cada PR y por qué
sq pr show -task N [-refresh]    # contexto para los revisores
sq delegate -role team-pr-reviewer -task N -catalog F   # devuelve assignment
sq pr verdict -assignment A < respuesta.md
sq pr post -task N [-dry-run]    # cambios pedidos (o -message para un comentario)
sq pr merge -task N [-dry-run]   # approve + squash and merge
sq pr metrics [-since 720h]
```

Cada salida es JSON. `next` dice el paso siguiente: `review`, `post`,
`merge`, `ask_human`, `wait_ci`, `wait_author` o `closed`.

## Calibración → publicación

1. **Calibración** (`review.mode: calibration`, por defecto): cada revisión que
   la squad quiere publicar te llega como borrador
   (`~/.squadron/reviews/<repo>-<n>.md`) y sale a GitHub solo si la apruebas.
   Tus aprobaciones y rechazos alimentan `sq trust`.
2. Cuando `sq trust` sugiera subir el nivel de `review` (10 decisiones seguidas
   sin rechazos), cambia a `review.mode: publish`: los cambios pedidos salen
   directo. Los desacuerdos y los comentarios libres siguen pasando por ti.
3. Con `task_types.review.autonomy: 2`, la squad mergea sola los PRs de riesgo
   bajo. Los de riesgo alto siempre pasan por ti.

## Identidad en GitHub

Por defecto todo sale con tu cuenta de `gh`, con el prefijo
`🤖 Revisión automatizada (SquadronAI)`. Para que los comentarios salgan de una
cuenta de servicio, crea un token para ella, guárdalo en una variable de
entorno y apúntala en `review.bot_token_env`. Aprobar y mergear siempre usa tu
cuenta: la responsabilidad del merge es humana.

## Programarlo

La revisión puede correr sola tres veces al día con una tarea programada de T3
Code en el proyecto donde vive `sq`, con este prompt:

> Usa la skill squadron-pr-review: revisa la cola de PRs del equipo. Lo que
> necesite mi decisión, déjalo listo con su propuesta y avísame al final.

Mientras estés en calibración, la corrida deja las propuestas pendientes; las
apruebas cuando la leas.

## Kit para el equipo

- Skill `preparar-pr` en el repo, para que la usen con Claude o Codex:

  ```sh
  sq skills install -only preparar-pr -claude-dir <repo>/.claude/skills -codex-dir ""
  ```

- `templates/github/pull_request_template.md` → `<repo>/.github/pull_request_template.md`.
- `templates/github/workflows/pr-first-pass.yml` → primera revisión IA en cada
  PR (requiere el secreto `CLAUDE_CODE_OAUTH_TOKEN`).
- Checks de CI requeridos con rulesets o branch protection. Sin CI, todo merge
  pasa por el humano.

## Límites conocidos

- `sq` corre con la identidad del humano: cualquier proceso con su sesión
  puede registrar una aprobación. La cita queda como auditoría; la garantía
  dura es de GitHub. Configura en cada repo **checks requeridos y revisión
  obligatoria** (rulesets o branch protection) para que ni `sq` ni nadie pueda
  saltárselos.
- La primera revisión IA de la capa 1 (`templates/github`) comenta directo en
  el PR: es informativa, no aprueba ni pide cambios, y solo tiene permiso para
  `gh pr comment`.

- La búsqueda usa `review-requested:@me`: los PRs llegan cuando el dev te pide
  revisión. Los que la squad ya conoce se siguen sincronizando aunque GitHub te
  saque de los revisores pedidos.
- `sq` no distingue quién corre `sq gate approve`: la regla de citar al humano
  la cumple la skill.
- Sin precios en `pricing`, el tope de gasto no ve el consumo de los modelos.
