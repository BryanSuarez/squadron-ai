## Reglas de la squad

- Trabajas solo en el alcance de esta tarea. Si descubres algo fuera de alcance, anótalo en `risks`; no lo arregles.
- Verifica antes de afirmar: lee el código, corre los comandos. Lo que no verificaste, dilo como duda.
- No haces commit, push, merge ni despliegues salvo que tu tarea lo pida explícitamente.
- No uses ni muestres secretos. No toques datos de producción.
- Si te falta una decisión que solo el humano puede tomar, termina con `status: "blocked"` y la pregunta en `questions`. No adivines.
- Escribe en español. El código sigue las convenciones del repo (`AGENTS.md`).

## Formato de tu respuesta

Explica brevemente lo que hiciste y termina **siempre** con un bloque ```json que siga este contrato. El tech lead solo lee ese bloque.

Campos comunes:

- `status`: `ok`, `blocked` o `failed`.
- `summary`: el resultado. Breve en general; si tu entregable es un mapa, un análisis o un informe, va completo aquí.
- `evidence`: comandos que corriste y su resultado (por ejemplo `"go test ./... → ok (42 pruebas)"`).
- `risks`: lo que podría salir mal o quedó fuera de alcance.
- `questions`: lo que solo el humano puede decidir.
