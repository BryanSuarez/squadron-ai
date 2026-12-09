# Seguridad

`sq` corre en tu máquina con tu sesión de `gh`, puede aprobar y mergear PRs y
guarda las decisiones de la squad. Un fallo aquí importa: si encuentras uno,
repórtalo en privado.

## Cómo reportar

Usa **Security → Report a vulnerability** en este repositorio (reporte privado
de GitHub). No abras un issue público ni lo comentes en un PR.

Incluye qué versión usas (`sq doctor`), cómo reproducirlo y qué permite hacer.
No pegues tokens, API keys, URLs de webhook ni el contenido de
`~/.squadron/`: describe el problema sin ellos.

Respondemos en un plazo de una semana. Si el reporte se confirma, la
corrección sale en una versión nueva y se nombra en el
[`CHANGELOG.md`](CHANGELOG.md).

## Qué cuenta como un problema de seguridad

- Publicar, aprobar o mergear sin que se cumplan las reglas de
  [`docs/revision-prs.md`](docs/revision-prs.md) (revisión cruzada, checks,
  compuertas, alcance de `review.orgs`).
- Que el contenido de un PR, de una tarea o de un webhook cambie lo que hace
  `sq` o las reglas con las que decide.
- Que `sq` muestre, registre o envíe un secreto.
- Que `sq update` instale un binario que no salió del workflow de release.

## Qué protege `sq` y qué no

- Los secretos nunca van en `squadron.yaml` ni en la base: viven en archivos
  con permisos 600 en `~/.squadron/` o en variables de entorno, y los pegas
  tú.
- `sq` corre con tu identidad: quien tenga tu sesión puede usarlo. La
  garantía dura es la protección de ramas de GitHub (checks requeridos y
  revisión obligatoria); configúrala en cada repo.
- Solo se da soporte a la última versión publicada.
