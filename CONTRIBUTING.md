# Cómo contribuir

Gracias por mejorar SquadronAI. Esto es lo que hace falta para que un cambio
entre sin vueltas.

## Preparar el entorno

Necesitas Go 1.26.3 o superior (lo que pide `go.mod`) y `gh`.

```sh
git clone https://github.com/BryanSuarez/squadron-ai.git && cd squadron-ai
make check     # gofmt, go vet y pruebas con -race
make install   # instala sq desde tu copia, marcado con +src
```

Si estás aprendiendo Go con este repo: [`docs/aprender-go.md`](docs/aprender-go.md).

## Reglas del código

Están en [`AGENTS.md`](AGENTS.md) y valen igual para personas y agentes. Las
que más se olvidan:

- **`sq` es determinista.** Nada de llamadas a modelos dentro del binario: lo
  que requiere criterio lo decide un agente; `sq` guarda estado, valida y
  aplica reglas.
- **Las salidas son JSON estable.** Cambiar o quitar un campo rompe a los
  agentes que lo leen: agrega campos, no los renombres. Si no hay otra
  salida, va en «Al actualizar» del [`CHANGELOG.md`](CHANGELOG.md).
- **El esquema de SQLite solo crece.** Una migración nueva al final
  (`internal/store/schema_vN.sql`); nunca edites una existente.
- **Cada corrección trae su prueba**, y la prueba falla sin la corrección.
- **Pocas dependencias.** Antes de agregar una, explica por qué la librería
  estándar no alcanza.
- **Nada atado a un equipo.** Organizaciones, claves de Linear y nombres de
  cuentas van en el `squadron.yaml` de cada quien, no en los valores de
  fábrica ni en los roles.

## Secretos

Nunca en un commit, en un PR ni en un issue: tokens, API keys, URLs de
webhook, archivos de `~/.squadron/`. Antes de cada commit revisa
`git diff --cached`. Las pruebas usan valores inventados.

## Commits y PRs

- Rama propia; no se trabaja en `main`.
- Conventional Commits en español (`feat:`, `fix:`, `docs:`…), sin
  atribución a IA.
- El PR cuenta qué resuelve, qué cambia, cómo se validó y qué límites deja.
- `make check` en verde antes de pedir revisión. El CI corre lo mismo más
  `govulncheck`.
- Si cambias un comando, actualiza `sq help` (`internal/cli/cli.go`), el
  README, la guía que corresponda en `docs/` y el `CHANGELOG.md`.

## Cambiar roles, contratos o skills

Viajan dentro del binario (`roles/`, `contracts/`, `skills/`, `templates/`).
Una skill debe nombrar solo comandos y opciones que existen: hay pruebas que
lo verifican. Para probar un rol sin recompilar, cópialo a
`~/.squadron/roles/<rol>.md`.

## Un fork con sus propias versiones

`sq update` baja las versiones de este repo y exige la atestación de su
workflow de release. Un fork que publique las suyas compila con
`-ldflags "-X github.com/BryanSuarez/squadron-ai/internal/cli.releaseRepo=owner/repo"`.

## Seguridad

Un problema de seguridad no va en un issue: [`SECURITY.md`](SECURITY.md).
