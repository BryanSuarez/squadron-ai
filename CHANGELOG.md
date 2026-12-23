# Cambios

Lo que cambia en cada versión de `sq`, de la más nueva a la más vieja. Las
versiones siguen `vMAYOR.MENOR.PARCHE`; `sq update` instala la última.

## v0.9.0 — 2026-12-23

La primera tarea de código real tardó 25 minutos: unos 5 de trabajo y 20
esperando al otro modelo, que gastaba siete minutos por participación en unas
cincuenta idas y vueltas de las que solo 40 segundos eran comandos. Con el
encargo completo, la misma revisión tarda entre 2 y 4 minutos.

### Nuevo

- `sq brief -for contrast|review`: arma el encargo completo para el otro
  proveedor —tarea, criterios, cambios, nota del autor, revisión anterior y
  formato exacto de la respuesta— y lo deja listo para `delegate_task`. El
  revisor ya no tiene que averiguar lo que el autor sabía, y sabe cómo trabajar
  sin internet. Se niega si hay cambios sin commit.
- `profiles.cross`: quién contrasta y revisa el trabajo propio, aparte de quién
  revisa los PRs del equipo. Sin él vale `review`. De fábrica usa esfuerzo
  medio: en la comparación con errores plantados que pasaban todas las pruebas
  encontró los mismos que el alto, en menos de la mitad del tiempo.
- El encargo del revisor pide leer cada `assert` nuevo: que las pruebas pasen no
  dice que prueben.

### Cambiado

- El segundo análisis corre a la vez que el trabajo y ya no lo frena. La
  revisión se pide apenas existe el commit, sin esperar al PR ni al CI.
- Un criterio se juzga por lo que dice: un aviso medio no incumple «sin avisos
  críticos ni altos». Un hallazgo importante necesita un caso concreto.
- La squad nunca trabaja en `main`, `master` ni la rama base: `sq repo prepare`
  y `sq brief` se niegan.
- El comentario de avance junta construir y probar en un paso, y muestra el
  segundo análisis en curso en vez de darlo por omitido.

### Corregido

- `sq review add` rechazaba la respuesta del revisor si decía `completed` en
  lugar de `ok`; ahora acepta las dos.

## v0.8.0 — 2026-12-22

### Nuevo: modo continuo

Un solo agente toma la tarea de Linear y trabaja en bucle hasta terminarla,
sin esperar a nadie: abre los PRs, comenta el resumen y la pasa a terminada.
El humano revisa el PR y decide el despliegue. Se activa por tipo de tarea, con
`task_types.<tipo>.autonomy: 3`; de fábrica sigue apagado.

- Skill `squadron-loop`: el recorrido completo. `squadron-tech-lead` queda para
  tareas grandes o instalaciones que aprueban cada paso.
- Dos cabezas: otro proveedor analiza la tarea al mismo tiempo, sin conocer la
  opinión del primero; donde no coinciden, decide la evidencia en el código.
- `sq review add`: el veredicto del otro proveedor queda registrado sobre el
  commit que leyó. En modo continuo, `sq linear finish` se niega sin su
  aprobación del último commit; uno nuevo necesita otra revisión.
- `sq progress`: un solo comentario en la tarea dice en qué paso va la squad,
  qué ya hizo y si necesita algo. Se apaga con `linear.progress: false`.
- `sq start -ref AI-123`: todo lo que un agente necesita para empezar, en una
  llamada de menos de un segundo. Solo toma tareas asignadas a ti y no repite
  una terminada.
- `sq repo list` y `sq repo prepare`: encuentra tus clones (`repos.dirs`) y
  crea, por tarea y repo, una copia de trabajo con su rama. No toca tu checkout
  y no copia un `.env` que nombre producción (lo dice en `envSkipped`).
- `sq repo clean`: borra las copias de las tareas cerradas, solo si no se
  pierde nada (sin cambios sin guardar y con todo subido a GitHub).
- `sq criteria set | show`: los criterios de aceptación mandan. El otro
  proveedor comprueba cada uno con evidencia y `sq linear finish` se niega si
  queda alguno sin cumplir. El resumen en Linear los lista para QA.
- Si falta una respuesta, la squad pregunta en el hilo del harness (T3 Code),
  nunca en Linear; en la tarea solo se ve que está esperando.
- `repos.ignored_checks`: checks de CI ajenos que no frenan un PR.

### Cambiado

- La base pasa al formato 9. Antes de migrar queda una copia al lado.
- Una tarea entregada puede volver a empezar: QA la devuelve y es la misma.
- `sq linear finish` también cierra la tarea en sq.
- `sq task move -to done` (o `closed`, si la entrega está aprobada) se niega
  mientras la tarea siga abierta en Linear: primero va `sq linear finish`. Así
  una tarea terminada siempre queda con su resumen y en su estado.

## v0.7.0 — 2026-12-22

### Al actualizar

- Corre también `sq skills install`: la skill del tech lead cambió.
- Escribir código exige Claude en tu T3. Si usas otro proveedor, define tu
  perfil `code` en `~/.squadron/squadron.yaml`.

### Nuevo

- `sq linear finish`: al terminar una tarea comenta en Linear un resumen para
  QA y producto (qué se hizo, cómo y dónde probarlo) y la mueve a
  `linear.finished_state` (de fábrica, `Finished`). Se niega si la entrega no
  está aprobada, si un PR no está bien o si la tarea es de otra persona, y no
  devuelve una tarea que QA ya tomó. Con `linear.comments: ask` (de fábrica)
  apruebas cada comentario antes de que salga con tu cuenta. La API key
  necesita permiso de escritura.

### Cambiado

- Todo el código lo escribe Claude Opus 5.5 (`code`), también las pruebas de
  `browser-qa`. Si no está disponible, `sq` detiene el encargo en vez de bajar
  a otro modelo.

### Corregido

- Consultar una tarea ya no le carga el consumo de esa conversación: solo
  cuenta el hilo que la dirige, y desde 15 minutos antes de empezar. Una
  consulta podía dejar una tarea sin presupuesto.
- El consumo de un especialista se asocia a su tarea aunque el tech lead haya
  recortado el encargo al delegarlo.
- `sq` se compila con Go 1.26.12, que corrige tres vulnerabilidades de
  `net/http` (GO-2026-7049, GO-2026-7051 y GO-2026-7052).

## v0.6.0 — 2026-12-08

### Al actualizar

- La configuración de fábrica ya no trae las organizaciones ni las claves de
  equipo de una squad concreta. Si eres tech lead, agrega las tuyas a
  `~/.squadron/squadron.yaml` (`review.orgs`, `review.issue_keys`) o vuelve a
  crear el archivo con `sq config init -teams … -tech-lead -orgs …`.
  `sq doctor` avisa si falta.
- `sq usage report` cambió los nombres de `total` (`runs`, `inputTokens`,
  `cachedTokens`, `outputTokens`, `minutes`), igual que las filas.
- La base pasa al formato 8. Antes de migrar queda una copia al lado
  (`squadron.db.antes-de-v8`).

### Nuevo

- `sq gate pending`: la bandeja de todo lo que espera tu decisión.
- `sq pr parts`: revisión de PRs grandes por partes, con el reparto aprobado
  por el humano.
- `sq pr shadow`: revisión en sombra de PRs ya cerrados, para medir cuánto
  coincide la squad con el humano sin publicar nada.
- `sq lessons add | list | retire`: las correcciones del humano viajan en los
  encargos del rol.
- `sq backup` y `sq clean`: copia consistente de la base y limpieza de
  encargos y borradores viejos.
- `sq doctor -catalog F`: revisa, con el catálogo de T3, que haya dos familias
  de proveedor y un modelo para cada rol.
- `sq templates export`: las plantillas (PR, workflow, barrido) viajan en el
  binario.
- `sq config show` y `sq config init -reviewer`.
- `sq help <comando>` y `-h` en cada comando y grupo.
- El tope de gasto cuenta el hilo del tech lead, no solo a los especialistas.

### Corregido

- Varios `sq` a la vez ya no fallan con «database is locked» ni pierden datos.
- Si GitHub no confirma una publicación, `sq pr post` no la repite sola
  (`-force` después de mirar el PR); una aprobación no se repite sobre el
  mismo commit.
- Un merge hecho a mano después de un intento fallido de la squad ya no se
  cuenta como suyo.
- `sq delegate` no gasta revisores en un PR con el CI en curso o en rojo, en
  borrador o con conflictos.
- Las rutas sensibles con `./`, `/` inicial o una carpeta sin comodines ya
  coinciden.
- `SHA-256`, `UTF-8` o `GPT-4` en un título ya no se toman por una tarea.
- `gh` colgado no deja colgado a `sq` (límite de 2 minutos); Ctrl+C corta
  limpio.
- Los registros de agentes detrás de un enlace simbólico se cuentan; los que
  no se pueden leer se avisan en vez de frenar todo.
- Una respuesta con más de un bloque de resultado, o que aprueba con
  hallazgos `major`, se rechaza.
- Los errores de uso salen también como JSON y con una pista de ayuda.

## v0.5.0 — 2026-12-08

- Tope de gasto en tokens por tarea, sin necesidad de precios.
- Familias de proveedor: el hub y la cuenta personal son un mismo lado en la
  revisión cruzada.
- Revisión cruzada automática dentro de cada tarea (`checks`).
- `sq linear issue | mine | sweep`: Linear directo con tu API key.
- La revisión de PRs solo corre en la instalación del tech lead
  (`review.enabled`) y en sus organizaciones (`review.orgs`).
- La aprobación en GitHub sale con cuenta de servicio o con tu autorización.
- `sq config init -teams`; base con permisos privados.

## v0.4.0 — 2026-12-04

- `sq doctor` y `sq update` (checksum y atestación de procedencia).
- Configuración por capas: tu `squadron.yaml` guarda solo lo que cambias.
- CI y releases firmadas para macOS y Linux (arm64 y amd64).
- Revisión de los PRs del equipo: cola, revisión cruzada por rondas,
  calibración, publicación y merge con reglas, métricas.
- Tipos de entregable, compuertas humanas, niveles de autonomía y medición de
  tokens.
- Roles, contratos de respuesta y delegación del escuadrón.
