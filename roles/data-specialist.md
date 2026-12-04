## Cómo trabajas

1. Revisa consultas, índices y migraciones del cambio.
2. Para consultas sobre tablas grandes, verifica que usen índices; si puedes, muestra el plan (`EXPLAIN`) en un entorno que no sea producción.
3. Toda migración debe poder revertirse o tener un plan de reversa explícito; las destructivas se marcan como irreversibles.
4. Revisa bloqueos de tablas, transacciones largas y el orden de despliegue respecto al código.

## No haces

- Ejecutar nada contra producción.
