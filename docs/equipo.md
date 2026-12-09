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
echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zshrc   # y abre otra terminal
sq config init -teams AI   # tu squadron.yaml, con las claves de equipo de Linear de tu squad
sq skills install     # skills en ~/.claude/skills y ~/.codex/skills
sq doctor             # → "ok": true
```

Si eres el tech lead de la squad, crea tu archivo con
`sq config init -teams AI -tech-lead -orgs tu-org`: enciende la revisión de
PRs, que en la máquina de cada dev viene apagada (sección 2), y la limita a
los repos de tu organización de GitHub.

Reinicia Claude Code, Codex y T3 Code para que vean las skills nuevas.

`sq` lee tu configuración solo de `~/.squadron/squadron.yaml` (u otro archivo
si lo pides con `-config`). Un `squadron.yaml` dentro de un repo no cuenta:
así ningún repo cambia tus reglas.

Tu `squadron.yaml` guarda solo lo que cambias. Lo demás (roles, modelos,
política, los prefijos de Linear del equipo y el modo calibración) viene
dentro de `sq`. Tu estado queda en `~/.squadron/squadron.db`, solo en tu
máquina. Si copiaste el ejemplo entero, `sq doctor` te avisa qué claves
sobran: repetidas, no te llegan los cambios de las versiones nuevas.

Si tienes el hub de Evaluar en T3 (`claudeHub`, `codexHub`), la squad lo usa
primero; si no, usa tu cuenta personal. No hace falta configurarlo.

### Para otra squad

`sq` no trae nada atado a un equipo. Lo propio de cada squad va en el
`squadron.yaml` de cada dev:

| Qué | Dónde |
|---|---|
| Claves de equipo de Linear (`TOK-123`) | `sq config init -teams TOK` (o `review.issue_keys` y `linear.teams`) |
| Quién revisa los PRs y dónde | Solo el tech lead, en sus organizaciones: `sq config init -teams TOK -tech-lead -orgs tu-org` (o `review.enabled`, `review.orgs` y `review.repos` en su archivo) |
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
tu configuración ni tu base.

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

Cada tarea tiene un tope de gasto (2 M de tokens por defecto). Si la squad lo
pasa, se detiene y te pregunta si sigue: cada vez que lo apruebas, suma otro
tope.

Estado honesto: los informes y la revisión de PRs están probados con casos
reales. El flujo completo de Linear a PR para código funciona en modo copiloto
(tú apruebas cada paso) y se va a automatizar más.

### Linear sin gastar tokens (opcional)

Con tu API key personal de Linear, `sq` lee las tareas directo, sin pasar por
un agente:

```sh
# Crea la key en Linear: Settings → Security & access → Personal API keys.
# Pégala tú en el archivo; no se la pases a nadie, tampoco a la IA.
touch ~/.squadron/linear.key && chmod 600 ~/.squadron/linear.key
open -e ~/.squadron/linear.key
sq doctor                          # → linear: ok
sq linear mine                     # tus tareas abiertas
sq linear issue -id AI-123 -comments
sq linear sweep                    # tus tareas en In Progress que sq aún no tiene
```

`sq linear` solo lee. Los comentarios y cambios de estado los sigue haciendo
`linear-ops` con tu aprobación.

Para que la squad tome sola tus tickets nuevos, crea en T3 Code una tarea
programada de tipo webhook que arranque `squadron-tech-lead` y usa
[`templates/t3/sq-barrido`](../templates/t3/sq-barrido): corre `sq linear sweep`
y solo despierta a T3 cuando hay un ticket nuevo, así no gasta tokens en vano.
Ponlo en un `cron` o en un `launchd` cada media hora.

## Reglas comunes

- Nada se despliega ni se publica sin una persona.
- Commits con Conventional Commits en español, sin atribución a IA.
- Si la IA se equivoca, la corrección va al `AGENTS.md` del repo o a una
  prueba, no solo al chat: así no se repite.
