-- Versión 8: lecciones del humano y revisiones en sombra.

-- Lo que el humano corrigió y quiere que la squad no repita. Cada lección la
-- aprobó él (quote) y viaja en los encargos del rol hasta que se retira.
CREATE TABLE lessons (
  id         INTEGER PRIMARY KEY,
  role       TEXT    NOT NULL,
  text       TEXT    NOT NULL,
  quote      TEXT    NOT NULL,            -- palabras del humano al aprobarla
  created_at INTEGER NOT NULL,
  retired_at INTEGER NOT NULL DEFAULT 0   -- 0 = vigente
);

CREATE INDEX lessons_role ON lessons (role, retired_at);

-- Revisión en sombra: la squad revisa un PR que el humano ya revisó, sin
-- publicar nada, para comparar su veredicto con el de él.
CREATE TABLE shadow_reviews (
  task_id     INTEGER PRIMARY KEY REFERENCES tasks (id),
  human       TEXT    NOT NULL,           -- approve | request_changes
  human_sha   TEXT    NOT NULL,           -- commit que revisó el humano
  reviewed_at INTEGER NOT NULL            -- cuándo lo revisó
);
