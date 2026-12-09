# Preguntas frecuentes

## Instalación

**`sq: command not found`.** `~/.local/bin` no está en tu `PATH`. Agrégalo al
archivo de tu shell (`~/.zshrc` en macOS, `~/.bashrc` en Linux) y abre otra
terminal. `sq doctor` lo confirma.

**¿Funciona en Windows?** No hay binario para Windows. En WSL funciona como en
Linux.

**`sq doctor` dice que mi configuración tiene claves de sobra.** Copiaste el
ejemplo entero. Tu `squadron.yaml` guarda solo lo que cambias; lo repetido te
deja sin las mejoras de las versiones nuevas. Bórralo de tu archivo.

**¿Dónde quedan mis datos?** En `~/.squadron/`: `squadron.yaml`
(configuración), `squadron.db` (estado), `briefs/` y `reviews/` (copias de
trabajo). Nada sale de tu máquina salvo lo que `sq` publica en GitHub con tu
aprobación.

## Uso

**`sq pr sync` dice que la revisión está apagada.** Es lo esperado en la
máquina de un dev: solo la instalación del tech lead revisa PRs. Pídele
revisión a él o revisa tú en GitHub.

**`sq delegate` dice que ningún candidato del perfil está disponible.** Tu T3
Code no tiene el modelo que pide el rol, o el rol necesita una herramienta
(Linear) que ninguna instancia tiene. `sq doctor -catalog F` dice qué rol y
por qué; se arregla en `profiles` o `provider_tools` de tu `squadron.yaml`.

**`sq delegate` se niega por presupuesto.** La tarea pasó su tope de tokens
(2 M por defecto). `sq task show -id N` muestra en qué se gastó. Si vale la
pena seguir, aprueba la compuerta `budget`: cada aprobación suma otro tope.

**`sq pr post` dice que un intento anterior quedó sin confirmar.** GitHub no
respondió y `sq` no sabe si la revisión se publicó. Mira el PR: si no está,
repite con `-force`; si está, no hace falta nada.

**Un PR no aparece en la cola.** Entran solo los PRs de `review.orgs` y
`review.repos` en los que te pidieron revisión a ti (no a un equipo). Los
demás salen en `outOfScope`.

**¿Por qué no revisa un PR con el CI en curso?** El autor casi siempre empuja
otro commit, y la revisión se perdería. Espera a que termine.

**No sé qué me está esperando.** `sq gate pending`.

## Seguridad y costo

**¿Puede mergear sin mí?** Solo si lo permites: autonomía 2 para `review`,
cuenta de servicio, dos revisores de proveedores distintos aprobando el mismo
commit, checks en verde y nada de riesgo alto. Sin cuenta de servicio, el
merge siempre pide tu autorización. Detalle en
[`revision-prs.md`](revision-prs.md).

**¿Cómo sé si puedo confiar en sus revisiones?** Con el modo sombra
(`sq pr shadow`): revisa PRs que tú ya revisaste y compara. Y empieza en
calibración, donde nada se publica sin que lo apruebes.

**¿Cuánto gasta?** `sq usage scan && sq usage report` muestra tokens y minutos
por tarea, rol y modelo. Con precios en `pricing`, también en dólares.

**¿Dónde pongo mi API key de Linear o el token del bot?** Tú, en un archivo
con permisos 600 en `~/.squadron/` o en una variable de entorno. Nunca en
`squadron.yaml`, en un repo ni en el chat con la IA.

## Mantenimiento

**¿Cómo respaldo mi estado?** `sq backup`. Para restaurar, con `sq` cerrado,
copia el respaldo sobre `~/.squadron/squadron.db` y borra los archivos `-wal`
y `-shm` que queden a su lado.

**Actualicé y algo anda mal.** Si la versión nueva cambió el formato de la
base, dejó una copia al lado (`squadron.db.antes-de-vN`). Instala la versión
anterior y restaura esa copia. Y reporta el problema.

**`~/.squadron` crece.** `sq clean` borra los encargos y borradores de más de
30 días.
