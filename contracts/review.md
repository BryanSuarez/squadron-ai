Campos de tu rol (obligatorios con `status: "ok"`): `verdict` (`approve` o `request_changes`) y `findings`. Cada hallazgo tiene `severity` (`blocker`, `major`, `minor` o `nit`), `message` y, si aplica, `file` y `line`. No se puede aprobar con un `blocker`.

```json
{
  "status": "ok",
  "summary": "Bien encaminado; falta validar el tamaño de página.",
  "verdict": "request_changes",
  "findings": [
    {"severity": "blocker", "file": "src/reports/export.ts", "line": 42, "message": "pageSize sin tope: un cliente puede pedir 1 000 000 filas."},
    {"severity": "nit", "file": "src/reports/export.ts", "line": 10, "message": "Nombre poco claro: data → rows."}
  ],
  "evidence": ["pnpm test reports → ok"],
  "risks": [],
  "questions": []
}
```
