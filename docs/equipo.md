# SquadronAI para el equipo

Guía para que cada dev use la squad en sus PRs y en sus tareas. No depende de
ningún repo: funciona igual en Bun, Laravel, Nest o Nuxt, porque cada skill
lee los comandos y estándares del repo donde corre (`AGENTS.md`, `CLAUDE.md`,
`package.json`, `composer.json`, `Makefile`).

## Qué necesitas

- Acceso al repo `squadron-ai` (pídeselo al tech lead).
- Go 1.26 o superior, y `gh` con sesión iniciada (`gh auth status`).
- Claude Code y Codex. Para delegar entre los dos proveedores, T3 Code.

## Instalación (5 minutos)

```sh
git clone git@github.com:BryanSuarez/squadron-ai.git
cd squadron-ai
make install                          # deja sq en $GOPATH/bin
mkdir -p ~/.squadron
cp squadron.example.yaml ~/.squadron/squadron.yaml
sq config validate                    # → "valid": true
sq skills install                     # skills para Claude y Codex
```

Para actualizar: `git pull && make install && sq skills install`.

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

- La squad revisa tu PR con dos modelos de proveedores distintos. Si piden
  cambios, recibes **una sola revisión**, con comentarios por línea marcados
  🛑 bloqueante, ⚠️ importante, 💡 menor y ✏️ detalle.
- Corriges 🛑 y ⚠️, empujas al mismo PR y la squad vuelve a revisar sola. No
  hace falta pedir revisión de nuevo.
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

## 2. Revisar el PR de un compañero

`sq pr sync` trae los PRs que **te** piden revisión, no solo al tech lead. Si
un compañero te pide revisión, en T3 Code: «usa squadron-pr-review». Mientras
estés en modo calibración, nada sale a GitHub sin que apruebes el texto.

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
bloquea cualquier paso que se las salte. Un spike no puede terminar en código.

Estado honesto: los informes y la revisión de PRs están probados con casos
reales. El flujo completo de Linear a PR para código funciona en modo copiloto
(tú apruebas cada paso) y se va a automatizar más.

## Reglas comunes

- Nada se despliega ni se publica sin una persona.
- Commits con Conventional Commits en español, sin atribución a IA.
- Si la IA se equivoca, la corrección va al `AGENTS.md` del repo o a una
  prueba, no solo al chat: así no se repite.
