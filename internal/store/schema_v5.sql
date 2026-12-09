-- Versión 5: familia del proveedor en la revisión cruzada.

-- La familia es el driver de T3 (claudeAgent, codex…). Dos instancias de la
-- misma familia (la cuenta personal y el hub) no cuentan como dos
-- proveedores. '' = filas de antes de esta versión: valen por su proveedor.
ALTER TABLE review_assignments ADD COLUMN family TEXT NOT NULL DEFAULT '';
ALTER TABLE reviews ADD COLUMN family TEXT NOT NULL DEFAULT '';
