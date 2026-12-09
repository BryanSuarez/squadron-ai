-- Versión 6: encargos de la squad en cada tarea.

-- sq delegate registra a quién encargó cada rol. En las tareas propias, la
-- revisión cruzada evita las familias que escribieron lo que se revisa sin
-- depender de que el tech lead recuerde el -avoid correcto.
CREATE TABLE delegations (
  id         INTEGER PRIMARY KEY,
  task_id    INTEGER NOT NULL REFERENCES tasks (id),
  role       TEXT    NOT NULL,
  provider   TEXT    NOT NULL,
  family     TEXT    NOT NULL,
  model      TEXT    NOT NULL,
  created_at INTEGER NOT NULL
);

CREATE INDEX delegations_task ON delegations (task_id);
