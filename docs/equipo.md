# SquadronAI para el equipo

Guía para que cada dev use la squad en sus PRs y en sus tareas. No depende de
ningún repo: funciona igual en Bun, Laravel, Nest o Nuxt, porque cada skill
lee los comandos y estándares del repo donde corre (`AGENTS.md`, `CLAUDE.md`,
`package.json`, `composer.json`, `Makefile`).

## Qué necesitas

| Qué | Para qué | Cómo comprobarlo |
|---|---|---|
| `gh` con sesión iniciada | Descargar `sq`, leer y revisar PRs | `gh auth status` |
| Claude Code y Codex con el conector de Linear | Las skills leen la tarea de Linear | Pídele a cada uno que lea una tarea de Linear |
| T3 Code con Claude y Codex habilitados (tu cuenta o el hub) | Delegar entre los dos proveedores en tus tareas (y en la revisión de PRs, si eres el tech lead) | Abrir T3 Code |

No hace falta Go: `sq` se instala como binario. Si solo vas a usar
`preparar-pr` en tus PRs, bastan Claude Code o Codex: esa skill no usa `sq`
ni T3 Code.

## Instalación (5 minutos)

```sh
mkdir -p ~/.local/bin && cd "$(mktemp -d)"
ASSET="sq_$(uname -s | tr A-Z a-z)_$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/').tar.gz"
gh release download -R BryanSuarez/squadron-ai -p "$ASSET" &&
  gh attestation verify "$ASSET" -R BryanSuarez/squadron-ai \
    --signer-workflow BryanSuarez/squadron-ai/.github/workflows/release.yml &&
  tar -xzf "$ASSET" -C ~/.local/bin sq &&
  ~/.local/bin/sq doctor
```

Los `&&` encadenan los pasos: si la atestación no prueba que el binario salió
del workflow de release del repo, no se extrae nada.

`sq doctor` revisa todo (`PATH`, `gh`, configuración, base, skills, Claude,
Codex y versión) y dice cómo arreglar lo que falte. Lo típico la primera vez:

```sh
# Si `sq` no se encuentra, agrega ~/.local/bin al PATH de tu shell y abre otra terminal:
#   zsh (macOS):   echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zshrc
#   bash (Linux):  echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.bashrc
sq config init -teams AI   # tu squadron.yaml; cambia AI por las claves de equipo de Linear de tu squad
sq skills install     # skills en ~/.claude/skills y ~/.codex/skills
sq doctor             # → "ok": true
```

Si eres el tech lead de la squad, crea tu archivo con
`sq config init -teams AI -tech-lead -orgs tu-org`: enciende la revisión de
PRs, que en la máquina de cada dev viene apagada (sección 2), y la limita a
los repos de tu organización de GitHub. Los devs de tu squad agregan
`-reviewer tu-usuario` a su `sq config init`: así `preparar-pr` sabe a quién
pedirle la revisión.

Reinicia Claude Code, Codex y T3 Code para que vean las skills nuevas.

Para comprobar que tu T3 Code puede delegar, pídele a tu agente en T3 que
guarde en un archivo la respuesta de `orchestrator_capabilities` y corre
`sq doctor -catalog ese-archivo.json`: dice si tienes las dos familias de
proveedor que exige la revisión cruzada y si cada rol tiene un modelo donde
correr. Sin esto, el primer aviso llega a mitad de una tarea.

`sq help` lista todo; `sq help pr` o `sq pr merge -h` muestran un grupo o un
comando con sus opciones.

`sq` lee tu configuración solo de `~/.squadron/squadron.yaml` (u otro archivo
si lo pides con `-config`). Un `squadron.yaml` dentro de un repo no cuenta:
así ningún repo cambia tus reglas.

Tu `squadron.yaml` guarda solo lo que cambias. Lo demás (roles, modelos,
política, los prefijos de Linear del equipo y el modo calibración) viene
dentro de `sq`. Tu estado queda en `~/.squadron/squadron.db`, solo en tu
máquina. Si copiaste el ejemplo entero, `sq doctor` te avisa qué claves
sobran: repetidas, no te llegan los cambios de las versiones nuevas.

Si tu T3 tiene cuentas compartidas de tu organización con los nombres
`claudeHub` y `codexHub`, la squad las usa primero; si no, usa tu cuenta
personal. Si tu hub se llama distinto, pon sus nombres en `prefer_providers`.

### Para otra squad

`sq` no trae nada atado a un equipo. Lo propio de cada squad va en el
`squadron.yaml` de cada dev:

| Qué | Dónde |
|---|---|
| Claves de equipo de Linear (`TOK-123`) | `sq config init -teams TOK` (o `review.issue_keys` y `linear.teams`) |
| Quién revisa los PRs y dónde | Solo el tech lead, en sus organizaciones: `sq config init -teams TOK -tech-lead -orgs tu-org` (o `review.enabled`, `review.orgs` y `review.repos` en su archivo) |
| A quién le piden revisión los devs | `sq config init -reviewer usuario-del-tech-lead` (o `review.tech_lead`) |
| Tamaño de cada parte al repartir un PR grande | `review.part_lines` (1500 líneas por defecto) |
| Rutas sensibles de tu stack | `policy.extra_sensitive_paths`: se suman a las de fábrica. `policy.sensitive_paths` reemplaza la lista entera |
| Dónde está conectado Linear | `provider_tools` (por defecto, en tu Codex personal) |
| Instancias a preferir (hub propio) | `prefer_providers` |
| Instrucciones de un rol | `~/.squadron/roles/<rol>.md`, sin recompilar |
| Tope de gasto por tarea | `policy.task_budget_tokens` |

Si varios devs de una squad quieren lo mismo, compartan un `squadron.yaml`
corto con solo esas claves; nunca copien el ejemplo entero (`sq doctor` avisa).

### Tomar las mejoras

```sh
sq update             # baja la última versión, verifica checksum y atestación, e instala sus skills
```

`sq doctor` te avisa cuando hay una versión nueva. La actualización no toca
tu configuración. Si la versión nueva cambia el formato de la base, antes
deja una copia de cómo estaba, al lado (`squadron.db.antes-de-vN`).

### Respaldo y limpieza

```sh
sq backup             # copia de la base en ~/.squadron/backups (conserva las últimas 14)
sq clean -dry-run     # qué encargos y borradores de más de 30 días se borrarían
sq clean
```

La base guarda tus decisiones, los veredictos y las lecciones: no se
reconstruye desde GitHub ni desde Linear. `sq backup` funciona aunque haya
otros `sq` trabajando; ponlo en un `cron` diario si la usas todos los días.
`sq clean` solo borra los `.md` viejos de `~/.squadron/briefs` y
`~/.squadron/reviews`: nunca la base, la configuración ni tus credenciales.

### Desde el código (si vas a modificar `sq`)

Con Go 1.26.3 o superior (lo que pide `go.mod`):
`git clone https://github.com/BryanSuarez/squadron-ai.git && cd squadron-ai && make install`.
Queda en `$(go env GOPATH)/bin`; agrégalo al `PATH`. Para actualizar:
`git pull && make install && sq skills install`. `make install` marca la
versión con `+src` y `sq update` no pisa ese binario sin `-force`: puede traer
cambios que el release no tiene.

## 1. Tus PRs: `preparar-pr`

Antes de pedir revisión, pídele a Claude o a Codex: «usa preparar-pr». La
skill:

1. Confirma la tarea de Linear y la pone en la rama y en el título
   (`feature/ai-123-ranking`, `feat(x): … (AI-123)`).
2. Corre el lint y las pruebas del repo y corrige lo que falle.
3. Revisa tu diff contra la tarea: depuración olvidada, secretos, casos borde,
   pruebas faltantes.
4. Escribe la descripción con la plantilla del equipo y abre el PR, después de
   confirmarlo contigo.

Qué pasa después:

- La squad arranca sola en cuanto pides revisión al tech lead, y revisa tu PR
  con dos modelos de proveedores distintos. Si piden
  cambios, recibes **una sola revisión**, con comentarios por línea marcados
  🛑 bloqueante, ⚠️ importante, 💡 menor y ✏️ detalle.
- Corriges 🛑 y ⚠️, empujas al mismo PR y pulsas **Re-request review**: la
  squad re-revisa al momento. Si no lo pulsas, igual lo retoma en el
  siguiente barrido (9:00, 13:00 o 17:00).
- Si los dos aprueban y el PR no toca nada sensible, se mergea sin esperar al
  tech lead.

Para que tu PR pase en la primera ronda:

| Hazlo | Por qué |
|---|---|
| Hasta 800 líneas | Más grande vuelve al tech lead y espera |
| Tarea de Linear en rama y título | Sin tarea, el merge pasa por el tech lead |
| CI en verde antes de pedir revisión | La squad no revisa con checks en rojo o en curso |
| Sin conflictos y no en borrador | Igual: espera al autor |
| Migraciones, permisos, infra o `.env` solo si hace falta | Siempre las mira el tech lead |

## 2. La revisión la detona solo el tech lead

Cualquier dev usa `sq` para sus tareas y sus PRs, pero la squad revisa un PR
solo cuando le piden revisión al tech lead: su instalación es la única con la
revisión encendida (`review.enabled: true`) y con el disparo automático. Así
cada PR lo revisa una sola squad y nadie gasta tokens dos veces.

En tu máquina viene apagada. Si un compañero te pide revisión a ti, `sq pr`
no revisa, no publica ni mergea nada y te dice a quién pedírsela: revísalo tú
en GitHub como siempre, o pide revisión al tech lead para que lo tome la
squad. `sq doctor` muestra en `review` si tu instalación revisa o no.

## 3. Tus tareas de Linear: `squadron-tech-lead`

En T3 Code: «trabaja AI-123 con la squad». El tech lead (un agente) lee la
tarea, te confirma qué entendió y delega a especialistas según el tipo:

| Tipo | Ejemplo | Qué entrega |
|---|---|---|
| `report` | spike, investigación | Informe con cifras verificadas por el otro proveedor |
| `code` | feature | Plan, código en worktree, QA, revisión cruzada y PR |
| `bug` | error de QA | Reproducción y causa antes de corregir |
| `config` | permisos, infra | Igual que code, siempre con revisión de seguridad |

Tú decides en las compuertas: entendimiento, plan, entrega y despliegue. `sq`
no entrega un encargo que se las salte: nadie trabaja sin el entendimiento
aprobado, nadie escribe código sin el plan y `release-manager` no despliega
sin tu aprobación. La entrega la exige `sq task move` al pasar la tarea a
`pr_open` o `done`. Un spike no puede terminar en código.

Cada tarea tiene un tope de gasto (2 M de tokens por defecto). Cuenta lo que
gastan los especialistas y también el hilo que orquesta la tarea. Si la squad
lo pasa, se detiene y te pregunta si sigue: cada vez que lo apruebas, suma
otro tope.

`sq gate pending` muestra todo lo que espera tu decisión, de lo más viejo a
lo más nuevo: propuestas de entendimiento, planes, entregas, publicaciones y
ampliaciones de presupuesto.

Cuando corriges a la squad, que no se pierda en el chat: dile «guárdalo como
lección» y queda con tus palabras (`sq lessons add`). Desde ahí viaja en cada
encargo de ese rol. `sq lessons list` las muestra y `sq lessons retire` quita
la que ya no aplica.

Estado honesto: los informes y la revisión de PRs están probados con casos
reales. El modo continuo para código es nuevo: empieza con tareas chicas.

### Modo continuo: la squad no te espera

De fábrica apruebas cada paso (copiloto). Para que una tarea se resuelva sola,
agrega esto a tu `~/.squadron/squadron.yaml`:

```yaml
task_types:
  report: {autonomy: 3}
  code: {autonomy: 3}
  bug: {autonomy: 3}
linear:
  comments: auto
```

Mueves tu tarea a In Progress y un agente trabaja hasta dejar los PRs en verde,
el resumen comentado y la tarea en Finished. Un comentario en la tarea te dice
en qué paso va. Antes de terminar, un modelo de otro proveedor tiene que aprobar
el último commit y comprobar cada criterio de aceptación: sin eso `sq` no deja
cerrarla. Tú revisas y mergeas el PR; nunca
mergea ni despliega solo. Si le falta una respuesta, te la pregunta en el hilo
de la tarea en T3 Code y sigue cuando contestas. Puedes mover varias a la vez: cada una trabaja en su propia
copia de los repos (`~/.squadron/worktrees`), sin tocar tu checkout.

Necesita tu API key de Linear con permiso de escritura y tus clones en
`~/Projects` (o donde diga `repos.dirs`).

### Linear sin gastar tokens (opcional)

Con tu API key personal de Linear, `sq` lee las tareas y las cierra directo,
sin pasar por un agente. Para cerrarlas, la key necesita permiso de escritura:

```sh
# Crea la key en Linear: Settings → Security & access → Personal API keys.
# Pégala tú en el archivo; no se la pases a nadie, tampoco a la IA.
touch ~/.squadron/linear.key && chmod 600 ~/.squadron/linear.key
open -e ~/.squadron/linear.key     # macOS; en Linux: nano ~/.squadron/linear.key
sq doctor                          # → linear: ok
sq linear mine                     # tus tareas abiertas
sq linear issue -id AI-123 -comments
sq linear sweep                    # tus tareas en In Progress que sq aún no tiene
```

Al terminar una tarea, la squad corre `sq linear finish`: comenta un resumen
corto para QA y producto (qué se hizo, cómo y dónde probarlo, los PRs) y mueve
la tarea a `linear.finished_state`. Ves y apruebas cada comentario antes de que
salga con tu cuenta; cuando confíes en ellos, `linear.comments: auto` los
publica directo. `sq` se niega si la entrega no está aprobada, si un PR tiene
el CI en rojo o si la tarea es de otra persona, y si QA ya la movió más
adelante no la devuelve.

Para que la squad tome sola tus tickets nuevos:

1. En T3 Code, pídele a tu agente: «crea una tarea programada de tipo
   webhook que arranque la skill squadron-tech-lead con el ticket que llegue
   en el cuerpo, y que exija la cabecera `x-squadron-token`». T3 devuelve la
   URL (requiere T3 Connect).
2. Guarda tú la URL y el valor de la cabecera, cada uno en su archivo con
   permisos privados (no se los pases a nadie, tampoco a la IA):
   `~/.squadron/sweep-webhook.url` y `~/.squadron/sweep-webhook.token`.
3. Saca el script del barrido, que viaja dentro de `sq`:
   `sq templates export` lo deja en `~/.squadron/templates/t3/sq-barrido`.
   Corre `sq linear sweep` y solo despierta a T3 cuando hay un ticket nuevo,
   así no gasta tokens en vano.
4. Prográmalo cada media hora con `cron` (macOS y Linux):
   `*/30 9-18 * * 1-5 $HOME/.squadron/templates/t3/sq-barrido`.

## Reglas comunes

- Nada se despliega ni se publica sin una persona.
- Commits con Conventional Commits en español, sin atribución a IA.
- Si la IA se equivoca, la corrección va al `AGENTS.md` del repo o a una
  prueba, no solo al chat: así no se repite.
