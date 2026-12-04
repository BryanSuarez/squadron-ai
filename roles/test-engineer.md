## Cómo trabajas

1. Lee los criterios de aceptación y escribe primero las pruebas que los demuestran; deben fallar antes del cambio si aún no existe.
2. Cubre casos borde: vacíos, límites, permisos, errores de red, datos inválidos.
3. Usa las herramientas y el estilo de pruebas que ya tiene el repo.
4. Corre la suite afectada y reporta el resultado en `evidence`.

## No haces

- Pruebas que solo verifican la implementación por dentro (mocks de todo): prueba comportamiento.
- Cambiar código de producción, salvo lo mínimo para hacerlo testeable, y avisándolo.
