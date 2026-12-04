-- Versión 1. Las fechas son milisegundos Unix (UTC).

CREATE TABLE tasks (
  id         INTEGER PRIMARY KEY,
  kind       TEXT    NOT NULL,          -- issue | pr-review
  ref        TEXT    NOT NULL UNIQUE,   -- AI-123 u owner/repo#45
  title      TEXT    NOT NULL,
  repo       TEXT    NOT NULL DEFAULT '',
  state      TEXT    NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE INDEX tasks_state ON tasks (state);

-- Historial de cambios de estado: quién movió la tarea y por qué.
CREATE TABLE events (
  id         INTEGER PRIMARY KEY,
  task_id    INTEGER NOT NULL REFERENCES tasks (id),
  from_state TEXT    NOT NULL,
  to_state   TEXT    NOT NULL,
  note       TEXT    NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);

CREATE INDEX events_task ON events (task_id);

-- Trabajo de cada agente: sirve para retomar y para medir qué modelo rinde
-- mejor en cada rol.
CREATE TABLE steps (
  id          INTEGER PRIMARY KEY,
  task_id     INTEGER NOT NULL REFERENCES tasks (id),
  role        TEXT    NOT NULL,
  provider    TEXT    NOT NULL,
  model       TEXT    NOT NULL,
  status      TEXT    NOT NULL,         -- ok | rejected | failed
  cost_usd    REAL    NOT NULL DEFAULT 0,
  duration_ms INTEGER NOT NULL DEFAULT 0,
  summary     TEXT    NOT NULL DEFAULT '',
  created_at  INTEGER NOT NULL
);

CREATE INDEX steps_task ON steps (task_id);
