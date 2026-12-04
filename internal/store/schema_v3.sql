-- Versión 3: revisión de los PRs del equipo.

-- Última foto del PR en GitHub, para decidir sin volver a consultarlo.
CREATE TABLE pull_requests (
  task_id      INTEGER PRIMARY KEY REFERENCES tasks (id),
  repo         TEXT    NOT NULL,
  number       INTEGER NOT NULL,
  head_sha     TEXT    NOT NULL,
  state        TEXT    NOT NULL,          -- OPEN | MERGED | CLOSED
  linked_issue TEXT    NOT NULL DEFAULT '',
  snapshot     TEXT    NOT NULL,          -- JSON de github.PR
  synced_at    INTEGER NOT NULL
);

-- Veredicto de cada revisor. Una ronda = todos los veredictos sobre un mismo
-- commit; cuando el autor sube cambios empieza otra.
CREATE TABLE reviews (
  id         INTEGER PRIMARY KEY,
  task_id    INTEGER NOT NULL REFERENCES tasks (id),
  round      INTEGER NOT NULL,
  head_sha   TEXT    NOT NULL,
  provider   TEXT    NOT NULL,
  model      TEXT    NOT NULL,
  verdict    TEXT    NOT NULL,            -- approve | request_changes
  summary    TEXT    NOT NULL,
  findings   TEXT    NOT NULL DEFAULT '[]',
  created_at INTEGER NOT NULL
);

CREATE INDEX reviews_task ON reviews (task_id, round);

-- Lo que la squad hizo en GitHub: evita repetirlo y alimenta las métricas.
CREATE TABLE pr_actions (
  id         INTEGER PRIMARY KEY,
  task_id    INTEGER NOT NULL REFERENCES tasks (id),
  round      INTEGER NOT NULL,
  action     TEXT    NOT NULL,            -- posted | commented | merged
  human      INTEGER NOT NULL,            -- 1 si lo autorizó el humano en una compuerta
  detail     TEXT    NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);

CREATE INDEX pr_actions_task ON pr_actions (task_id);
