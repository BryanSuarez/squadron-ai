-- Versión 9: criterios de aceptación, avance visible y revisión cruzada de las
-- tareas propias.

-- Por dónde va cada tarea. Un paso puede repetirse: se construye, se prueba y
-- se vuelve a construir.
CREATE TABLE progress (
  id         INTEGER PRIMARY KEY,
  task_id    INTEGER NOT NULL REFERENCES tasks (id),
  step       TEXT    NOT NULL,
  note       TEXT    NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);

CREATE INDEX progress_task ON progress (task_id, id);

-- Veredicto de otro proveedor sobre lo que hizo la squad. Vale solo para el
-- commit que revisó: uno nuevo necesita otro veredicto.
CREATE TABLE cross_reviews (
  id         INTEGER PRIMARY KEY,
  task_id    INTEGER NOT NULL REFERENCES tasks (id),
  pr         TEXT    NOT NULL DEFAULT '',  -- owner/repo#N; vacío = un informe
  sha        TEXT    NOT NULL DEFAULT '',
  reviewer   TEXT    NOT NULL,             -- proveedor/modelo
  verdict    TEXT    NOT NULL,             -- approve | request_changes
  summary    TEXT    NOT NULL,
  findings   TEXT    NOT NULL,             -- JSON
  criteria   TEXT    NOT NULL,             -- JSON: criterios que comprobó
  created_at INTEGER NOT NULL
);

CREATE INDEX cross_reviews_task ON cross_reviews (task_id, pr, id);

-- Criterios de aceptación de una tarea: la vara con la que se da por cumplida.
CREATE TABLE criteria (
  task_id INTEGER NOT NULL REFERENCES tasks (id),
  n       INTEGER NOT NULL,
  text    TEXT    NOT NULL,
  PRIMARY KEY (task_id, n)
);
