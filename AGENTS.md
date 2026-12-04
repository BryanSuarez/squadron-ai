# Reglas para agentes en este repo

- Responde y documenta en español. El código (identificadores) va en inglés; los
  comentarios y mensajes al usuario, en español.
- Go idiomático: `gofmt`, errores envueltos con `%w`, sin pánicos fuera de
  `main`, pruebas en tabla. Pocas dependencias: antes de agregar una, justifica
  por qué la librería estándar no alcanza.
- `sq` es determinista: nada de llamadas a modelos dentro de este binario. Lo
  que requiere criterio lo decide un agente; `sq` guarda estado, valida y
  aplica reglas.
- Todas las salidas de `sq` son JSON estable: cambiar un campo rompe a los
  agentes que lo leen.
- El esquema de SQLite solo crece: agrega una migración nueva al final de
  `migrations`; nunca edites una existente.
- Antes de terminar: `make check` en verde.
- Commits con Conventional Commits en español, sin `Co-Authored-By` ni
  atribución a IA. No hagas commit, push ni publiques sin autorización.
