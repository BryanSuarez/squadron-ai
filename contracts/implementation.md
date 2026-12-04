Campos de tu rol (obligatorios con `status: "ok"`): `changes` (cada archivo tocado) y `evidence` (pruebas corridas). Si creaste rama, `branch`.

```json
{
  "status": "ok",
  "summary": "Agregué el endpoint de exportación con paginación.",
  "branch": "feat/ai-123-exportar-reporte",
  "changes": [{"file": "src/reports/export.ts", "summary": "nuevo endpoint"}],
  "evidence": ["pnpm test reports → ok (18 pruebas)"],
  "risks": [],
  "questions": []
}
```
