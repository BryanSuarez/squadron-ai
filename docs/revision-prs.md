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
| Solo revisa la instalación del tech lead (`review.enabled: true`). En la de un dev, `sq pr sync`, `show`, `verdict`, `post` y `merge` se niegan sin consultar GitHub, aunque le pidan revisión | `loadReviewConfig` |
| Solo entran a la cola los PRs de `review.orgs` y `review.repos`, y solo si te piden revisión a ti, no a un equipo. Los demás salen en `outOfScope` sin leerse | `prSync`, `github.ReviewRequested` |
| La configuración sale de `~/.squadron/squadron.yaml` o de `-config`: un `squadron.yaml` en un repo no cambia las reglas | `config.Find` |
| Con cuenta de servicio, las revisiones, la aprobación y el merge salen con ella; sin ella, el merge siempre pide tu autorización | `github.Client`, `prMerge` |
| Nada se publica, aprueba ni mergea sin pasar por `sq pr post` o `sq pr merge` | skill + rol |
| Un veredicto solo cuenta contra un **encargo** que sq creó al delegar: proveedor, modelo y commit salen del encargo; un resultado sobre un commit viejo se rechaza | `prVerdict` |
| Hacen falta veredictos de **dos familias de proveedor distintas** sobre el **mismo commit**: tu Codex personal y el del hub cuentan como una sola | `review.RoundFor` |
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
| Un PR repartido en partes no se decide hasta que **cada parte** tiene dos familias sobre el mismo commit; el reparto lo aprueba el humano (compuerta `plan`) | `review.RoundPlanned`, `prParts` |
| Un PR que no está listo (CI en curso o en rojo, borrador, conflictos) no gasta revisores: `sq delegate` se niega | `delegate` |
| Si GitHub no confirma una publicación, no se repite sola: hay que mirar el PR y usar `-force` | `publish` |
| Una revisión en sombra nunca llega a GitHub: `sq pr post`, `merge` y `parts` se niegan | `notShadow` |

## Comandos

```sh
sq pr sync                       # la cola: qué sigue con cada PR y por qué
sq pr show -task N [-refresh]    # contexto para los revisores
sq pr parts -task N [-dry-run]   # reparte un PR grande en partes (lo apruebas tú)
sq delegate -role team-pr-reviewer -task N -catalog F [-part P]   # devuelve assignment
sq pr verdict -assignment A < respuesta.md
sq pr post -task N [-dry-run]    # cambios pedidos (o -message para un comentario)
sq pr merge -task N [-dry-run]   # approve + squash and merge
sq pr metrics [-since 720h]
sq pr shadow [-ref owner/repo#N] # revisión en sombra de un PR ya cerrado
sq gate pending                  # todo lo que espera tu decisión
```

Solo funcionan con `review.enabled: true` (la instalación del tech lead);
`sq pr metrics` es de solo lectura y corre en cualquiera.

Cada salida es JSON. `next` dice el paso siguiente: `review`, `post`,
`merge`, `ask_human`, `wait_ci`, `wait_author` o `closed`.

## PRs grandes: por partes

Un PR que pasa el tope (`policy.max_changed_lines`, 800 líneas) te llega
antes de gastar en revisores. Tienes dos salidas: pedirle al autor que lo
divida (`sq pr post -message`) o revisarlo por partes:

1. `sq pr parts -task N -dry-run` muestra el reparto: partes de hasta
   `review.part_lines` líneas (1500), agrupadas por carpeta.
2. `sq pr parts -task N` lo propone en la compuerta `plan`. Cuesta dos
   revisiones por parte, por eso lo apruebas tú.
3. Cada parte se delega a dos familias (`sq delegate … -part P`) y el PR se
   decide cuando todas las partes tienen sus dos veredictos.

Un commit nuevo del autor exige reparto y revisión completos otra vez: no hay
revisión incremental.

## Modo sombra: medir antes de confiar

Antes de darle más autonomía a la squad, compárala contigo sin arriesgar un
PR real. Elige PRs ya cerrados que tú revisaste:

```sh
sq pr shadow -ref tu-org/repo#123     # crea la revisión en sombra
# delega los dos revisores y registra sus veredictos, como en una revisión normal
sq pr shadow                          # resultado: cuánto coincide la squad contigo
```

`sq` toma tu último veredicto en ese PR (aprobaste o pediste cambios; no
cuentan los comentarios, las revisiones del autor ni las que publicó la
squad) y lo compara con el de la squad. El veredicto tuyo no se muestra hasta
que la squad termina, y el encargo les pide a los revisores no leer las
revisiones que ya tiene el PR.

| Resultado | Qué significa |
|---|---|
| `agree` | La squad decidió lo mismo que tú |
| `squad_stricter` | Tú aprobaste y la squad pide cambios: en `blockers` está qué habría frenado. O encontró algo real o es una falsa alarma |
| `squad_looser` | Tú pediste cambios y la squad aprobó: el caso que más importa antes de dejarla mergear sola |
| `split` | Los dos revisores no coincidieron entre sí: en una revisión real te habría llegado a ti |

Lo que aprendas de cada caso, guárdalo con `sq lessons add -role
team-pr-reviewer`: viaja en los encargos siguientes. Junta al menos 10
sombras antes de decidir. Una sombra no publica, no aprueba ni mergea nada, y
no cuenta en `sq pr metrics`.

## Calibración → publicación

1. **Calibración** (`review.mode: calibration`, por defecto): cada revisión que
   la squad quiere publicar te llega como borrador
   (`~/.squadron/reviews/<repo>-<n>.md`) y sale a GitHub solo si la apruebas.
   Tus aprobaciones y rechazos alimentan `sq trust`.
2. Cuando `sq trust` sugiera subir el nivel de `review` (10 decisiones seguidas
   sin rechazos), cambia a `review.mode: publish`: los cambios pedidos salen
   directo. Los desacuerdos y los comentarios libres siguen pasando por ti.
3. Con `task_types.review.autonomy: 2` y una cuenta de servicio
   (`review.bot_token_env`), la squad mergea sola los PRs de riesgo bajo. Los
   de riesgo alto siempre pasan por ti.

## Identidad en GitHub

Por defecto todo sale con tu cuenta de `gh`, con el prefijo
`🤖 Revisión automatizada (SquadronAI)`. Para que salga de una cuenta de
servicio, crea un token para ella, guárdalo en una variable de entorno y
apúntala en `review.bot_token_env`: con ella se publican las revisiones, se
aprueba y se mergea.

El token necesita lo justo para eso. Si es de grano fino (*fine-grained*),
limítalo a los repos del equipo con **Pull requests: lectura y escritura** y
**Contents: lectura y escritura** (el merge escribe en la rama). Si es
clásico, el alcance `repo`. La cuenta debe poder escribir en esos repos y no
ser la autora de los PRs: GitHub no deja aprobar un PR propio. El token lo
creas y lo guardas tú; `sq` solo lee el nombre de la variable.

Sin cuenta de servicio, `sq pr merge` nunca aprueba ni mergea sin que
autorices la compuerta `merge`, aunque el nivel de autonomía sea 2: la
aprobación saldría a tu nombre y contaría para la protección de la rama como
si tú hubieras revisado.

## Disparo automático

La revisión arranca sola cuando alguien le pide revisión al tech lead, sin
que abra nada. Que le pidan revisión a otro dev no la detona: en su
instalación la revisión está apagada y no tiene este disparo.

```
GitHub: piden revisión a @tu-usuario
   → webhook de la org (evento pull_request, firmado con un secreto)
   → tarea programada de T3 Code de tipo webhook
   → hilo nuevo en el proyecto SquadronAI: skill squadron-pr-review
```

- **Webhook al instante.** T3 filtra el evento: `pull_request`, acción
  `review_requested` y `requested_reviewer.login` igual a tu usuario. Verifica
  la firma `X-Hub-Signature-256` y descarta las entregas repetidas. Si T3 está
  cerrado, el relay guarda el evento hasta 24 horas.
- **Barrido de respaldo.** Una tarea programada corre la misma skill a las
  9:00, 13:00 y 17:00 de lunes a viernes. Atiende lo que no trae webhook: el
  CI que pasó a verde, los commits nuevos de un autor que no volvió a pedir
  revisión y los eventos perdidos.
- **El webhook solo avisa.** La cola sale de `sq pr sync`, nunca del cuerpo
  del webhook. Un PR no puede inyectar instrucciones por esa vía.

Cuando el autor corrige y pulsa **Re-request review**, GitHub vuelve a enviar
`review_requested` y la squad re-revisa al momento.

### Configurarlo (una vez por tech lead)

Requiere T3 Connect activado en T3 Code: sin él, T3 no entrega URL de webhook.
El webhook de organización lo crea un **owner** de la organización de GitHub;
si no lo eres, pídele el paso 4 a uno o crea el webhook repo por repo
(alternativa al final de esta sección).

Antes, enciende la revisión en tu instalación y limítala a tu organización:
`review.enabled: true` y `review.orgs: [tu-org]` en tu
`~/.squadron/squadron.yaml` (o créalo con
`sq config init -tech-lead -orgs tu-org`). `sq doctor` debe mostrar `review`
encendida y sin avisos.

1. Genera el secreto con permisos privados:

   ```sh
   (umask 077; openssl rand -hex 32 > ~/.squadron/webhook.secret)
   ```

2. Pídele a tu agente en T3: «programa la revisión automática de PRs con
   webhook». Crea, en el proyecto de T3 donde corres la squad (cualquier
   carpeta sirve; no hace falta clonar este repo), una tarea programada de
   tipo webhook que arranque la skill `squadron-pr-review`, con:
   - filtros: `headers.x-github-event` = `pull_request`, `body.action` =
     `review_requested` y `body.requested_reviewer.login` = tu usuario;
   - firma: cabecera `x-hub-signature-256`, hex, prefijo `sha256=`, con el
     secreto del paso 1;
   - `dedupe.replayKey` = `{{headers.x-github-delivery}}`, para que una
     reentrega de GitHub no dispare otra corrida, y `coalesceKey` =
     `{{body.pull_request.html_url}}`;
   - un hilo nuevo por corrida.

   T3 devuelve la URL. Guárdala igual de privada; lleva un token:
   `(umask 077; echo '<url>' > ~/.squadron/webhook.url)`. `umask` no cambia
   un archivo que ya existía: asegúralo con
   `chmod 600 ~/.squadron/webhook.secret ~/.squadron/webhook.url`.
3. Dale a `gh` permiso para webhooks de organización (abre el navegador):
   `gh auth refresh -h github.com -s admin:org_hook`.
4. Crea el webhook en la org:

   ```sh
   gh api orgs/<ORG>/hooks --input - <<JSON
   {"name": "web", "active": true, "events": ["pull_request"],
    "config": {"url": "$(cat ~/.squadron/webhook.url)", "content_type": "json",
               "secret": "$(cat ~/.squadron/webhook.secret)", "insecure_ssl": "0"}}
   JSON
   ```

5. Pruébalo pidiéndote revisión en un PR: aparece un hilo nuevo en ese
   proyecto de T3.
6. Crea el barrido de respaldo. Pídele a tu agente en T3: «programa la skill
   squadron-pr-review de lunes a viernes a las 9:00, 13:00 y 17:00, en un
   hilo nuevo cada vez». Es una tarea programada por horario, sin webhook.

Sin permisos de owner, el paso 4 se hace por repo, con permisos de
administrador en cada uno:

```sh
gh api repos/<ORG>/<REPO>/hooks --input - <<JSON
{"name": "web", "active": true, "events": ["pull_request"],
 "config": {"url": "$(cat ~/.squadron/webhook.url)", "content_type": "json",
            "secret": "$(cat ~/.squadron/webhook.secret)", "insecure_ssl": "0"}}
JSON
```

Mientras estés en calibración, cada hilo deja las propuestas pendientes y las
apruebas cuando lo abras.

## Kit para el equipo

- Skill `preparar-pr` en el repo, para que la usen con Claude o Codex:

  ```sh
  sq skills install -only preparar-pr -claude-dir <repo>/.claude/skills -codex-dir ""
  ```

- Las plantillas viajan dentro de `sq`: `sq templates export` las deja en
  `~/.squadron/templates` (o en la carpeta de `-dir`).
- `github/pull_request_template.md` → `<repo>/.github/pull_request_template.md`.
- `github/workflows/pr-first-pass.yml` → `<repo>/.github/workflows/`: primera
  revisión IA en cada PR (requiere el secreto `CLAUDE_CODE_OAUTH_TOKEN` en el
  repo).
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

- La búsqueda usa `user-review-requested:@me`: los PRs llegan cuando el dev te
  pide revisión a ti; un pedido a un equipo del que eres parte no cuenta. Los que la squad ya conoce se siguen sincronizando aunque GitHub te
  saque de los revisores pedidos.
- `sq` no distingue quién corre `sq gate approve`: la regla de citar al humano
  la cumple la skill.
- `review.enabled` es una regla de cada instalación, no un permiso: evita que
  la máquina de un dev revise por descuido o por una tarea programada, pero un
  dev puede encenderla en su propio archivo. Lo que impide un merge sin el
  tech lead sigue siendo la protección de ramas de GitHub.
- La familia es el driver de T3, no el modelo: si agregas a un perfil un
  candidato de opencode que corre un modelo de OpenAI, sq lo cuenta como otra
  familia que codex.
- La revisión por partes reparte por archivos: un cambio que solo se entiende
  leyendo dos partes juntas puede pasar. Para esos PRs, pide dividirlos.
- El modo sombra compara contra el último commit del PR. Si tú revisaste un
  commit anterior, el resultado lo marca (`staleHuman`) y la comparación es
  aproximada. Los revisores pueden ver en GitHub las revisiones ya
  publicadas: el encargo les pide no leerlas, pero `sq` no puede impedirlo.
- El costo del hilo del tech lead se reconoce por la marca que `sq` imprime
  al consultar una tarea. Los subagentes que ese hilo lance por fuera de
  `sq delegate` no se cuentan.
- Sin precios en `pricing` rige solo el tope en tokens
  (`policy.task_budget_tokens`); el de dólares no ve el consumo de los modelos.
