Campo de tu rol (obligatorio con `status: "ok"`): `plan` con `size` (`S`, `M`, `L` o `XL`) y `subtasks`. Cada subtarea tiene `id`, `role` (un rol de la squad), `title` y `dependsOn` (ids que deben terminar antes). Sin ciclos: el tech lead ejecuta en paralelo las que no dependen entre sí.

```json
{
  "status": "ok",
  "summary": "Dos cambios independientes en API y UI, luego pruebas de punta a punta.",
  "plan": {
    "size": "M",
    "subtasks": [
      {"id": "api", "role": "developer", "title": "Endpoint de exportación"},
      {"id": "ui", "role": "developer", "title": "Botón y descarga en la tabla"},
      {"id": "e2e", "role": "browser-qa", "title": "Exportar desde la app", "dependsOn": ["api", "ui"]}
    ]
  },
  "risks": ["El reporte grande puede pasar el límite de 30 s"],
  "questions": []
}
```
