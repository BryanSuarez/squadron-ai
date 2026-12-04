-- Versión 2: tipo de tarea, compuertas humanas y consumo de tokens.

ALTER TABLE tasks ADD COLUMN type TEXT NOT NULL DEFAULT '';

-- Cada decisión del humano en una compuerta. La última fila de una tarea y
-- compuerta es la vigente. Las rechazadas cuentan como correcciones para
-- calcular la confianza por tipo de tarea.
CREATE TABLE gates (
  id         INTEGER PRIMARY KEY,
  task_id    INTEGER NOT NULL REFERENCES tasks (id),
  gate       TEXT    NOT NULL,          -- understanding | plan | delivery | merge | deploy
  status     TEXT    NOT NULL,          -- pending | approved | rejected
  proposal   TEXT    NOT NULL DEFAULT '',
  quote      TEXT    NOT NULL DEFAULT '', -- palabras del humano al decidir
  created_at INTEGER NOT NULL
);

CREATE INDEX gates_task ON gates (task_id, gate);

-- Consumo de cada agente, leído de los registros de Claude y Codex.
CREATE TABLE usage (
  source        TEXT    PRIMARY KEY,    -- archivo de registro del agente
  provider      TEXT    NOT NULL,
  model         TEXT    NOT NULL,
  role          TEXT    NOT NULL,
  ref           TEXT    NOT NULL,
  calls         INTEGER NOT NULL,
  input_tokens  INTEGER NOT NULL,
  cached_tokens INTEGER NOT NULL,
  output_tokens INTEGER NOT NULL,
  started_at    INTEGER NOT NULL,
  finished_at   INTEGER NOT NULL
);

CREATE INDEX usage_ref ON usage (ref);
