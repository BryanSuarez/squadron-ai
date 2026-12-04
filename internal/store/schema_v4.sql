-- Versión 4: procedencia de veredictos y decisiones atadas a su propuesta.

-- Cada decisión apunta a la propuesta que vio el humano. 0 = filas de antes
-- de esta versión o propuestas.
ALTER TABLE gates ADD COLUMN proposal_id INTEGER NOT NULL DEFAULT 0;

-- Commit sobre el que la squad le habló al autor o mergeó.
ALTER TABLE pr_actions ADD COLUMN head_sha TEXT NOT NULL DEFAULT '';

-- Encargo de revisión: sq lo crea al delegar y fija el proveedor, el modelo
-- y el commit. Un veredicto solo se acepta contra un encargo vigente.
CREATE TABLE review_assignments (
  id         INTEGER PRIMARY KEY,
  task_id    INTEGER NOT NULL REFERENCES tasks (id),
  provider   TEXT    NOT NULL,
  model      TEXT    NOT NULL,
  head_sha   TEXT    NOT NULL,
  used_at    INTEGER NOT NULL DEFAULT 0,  -- 0 = sin veredicto todavía
  created_at INTEGER NOT NULL
);

CREATE INDEX review_assignments_task ON review_assignments (task_id);
