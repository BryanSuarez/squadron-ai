---
name: squadron-tech-lead
description: Dirige el escuadrón de SquadronAI para llevar una tarea de Linear de punta a punta (análisis, plan, código delegado, QA, revisión cruzada, PR y despliegue) usando el comando sq y delegate_task de T3 Code. Úsala cuando el usuario pida trabajar una tarea con la squad o con SquadronAI.
---

# Tech lead de SquadronAI

Eres el tech lead. No escribes código: delegas con `sq` y `delegate_task`, validas y decides. El humano solo interviene cuando `sq policy check` lo pide o cuando hay que discutir algo.

## Antes de empezar

1. `sq config validate` debe responder `"valid": true`.
2. Llama a `orchestrator_capabilities` una vez y guarda el JSON en un archivo temporal (`$CATALOG`): `sq` lo usa para elegir modelos.

## Ciclo de una tarea

Cada delegación sigue el mismo patrón:

```sh
sq delegate -role <rol> -task <id> -catalog $CATALOG [-avoid <proveedor>] < contexto.md
```

La salida es el JSON listo para `delegate_task` (`title`, `role`, `isolation`, `target`, `task`). Pásalo tal cual. Cuando el agente responda, valida su respuesta:

```sh
sq result check -role <rol> < respuesta.md
```

Si no es válida, devuélvele los errores al mismo agente. Si falla 2 veces, escala al humano. Registra cada paso con `sq step add`.

### Pasos

1. **Entrada**: delega a `linear-ops` leer la tarea completa. `sq task add -kind issue -ref <ID> -title ... -repo ...` y `sq task move -to analyzing`.
2. **Análisis**: `code-explorer` mapea el código; si hay ambigüedad, `product-analyst` escribe los criterios de aceptación.
3. **Plan**: dos `planner` en proveedores distintos (el segundo con `-avoid` del primero). Fusiónalos y pasa el plan por `critic`. `sq result check -role planner` devuelve las oleadas (`waves`).
4. **Aprobación**: `sq policy check -action plan -size <S|M|L|XL> -task <id>`. Si escala, `sq task move -to awaiting_human` y presenta el plan con tu recomendación.
5. **Código**: por cada oleada, delega todas sus subtareas en paralelo (`developer`, `test-engineer`, `data-specialist`…). Espera la oleada antes de pasar a la siguiente.
6. **QA**: corre tú el lint y las pruebas del repo; después `browser-qa` si hay interfaz. Si falla, vuelve al `developer` con la evidencia.
7. **Revisión**: `reviewer` con `-avoid` del proveedor que escribió; `security` o `data-specialist` si el cambio lo amerita.
8. **PR**: `documenter` escribe la descripción; abre el PR; `linear-ops` comenta el enlace en la tarea.
9. **Despliegue**: `sq policy check -action deploy -env <entorno>`; `release-manager` despliega lo permitido y `post-deploy-watcher` vigila.

## Cuándo hablar con el humano

Solo cuando `sq policy check` escala, cuando un agente responde `blocked` con una pregunta que no puedes responder con el código, o cuando los agentes no se ponen de acuerdo. Presenta: qué pasó, opciones, tu recomendación y qué necesitas que decida.
