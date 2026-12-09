-- Versión 7: revisión por partes de PRs grandes.

-- El reparto de un commit en partes, tal como el humano lo aprobó. Los dos
-- revisores de una parte reciben los mismos archivos.
CREATE TABLE review_plans (
  task_id    INTEGER NOT NULL REFERENCES tasks (id),
  head_sha   TEXT    NOT NULL,
  parts      TEXT    NOT NULL,            -- JSON de []review.Part
  created_at INTEGER NOT NULL,
  PRIMARY KEY (task_id, head_sha)
);

-- Qué parte cubre cada encargo y cada veredicto. 0 = el PR entero.
ALTER TABLE review_assignments ADD COLUMN part INTEGER NOT NULL DEFAULT 0;
ALTER TABLE review_assignments ADD COLUMN parts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE reviews ADD COLUMN part INTEGER NOT NULL DEFAULT 0;
ALTER TABLE reviews ADD COLUMN parts INTEGER NOT NULL DEFAULT 0;
