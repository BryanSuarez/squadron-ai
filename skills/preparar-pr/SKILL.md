---
name: preparar-pr
description: Deja un cambio listo para pedir revisión al tech lead - corre lint y pruebas, hace una autorrevisión, enlaza la tarea de Linear y escribe la descripción del PR con la plantilla del equipo. Úsala antes de abrir un PR o de pedir revisión.
---

# Preparar el PR

Objetivo: que el PR llegue limpio a la revisión y pase en la primera ronda. La revisión la hace SquadronAI (dos modelos de proveedores distintos) y solo llega al tech lead lo que tiene riesgo; un PR que cumple esto se mergea sin esperar a nadie.

1. **Tarea**: identifica la tarea de Linear (por la rama o pregúntala). Sin tarea no se pide revisión. El ID (`AI-123`) va en el nombre de la rama (`feature/ai-123-ranking`) **y** en el título del PR: así la squad la encuentra sola.
2. **Calidad**: corre el lint y las pruebas del repo (mira `AGENTS.md`, `package.json`, `Makefile` o `composer.json`). Si algo falla, corrígelo; no lo desactives. Si tocaste lógica nueva, agrega sus pruebas.
3. **Autorrevisión**: lee el diff completo contra la tarea. Busca código de depuración, archivos que no tocan la tarea, secretos, casos borde sin manejar y pruebas faltantes.
4. **Tamaño**: `sq config show` dice el tope en `policy.maxChangedLines` (800 si no hay sq). Si el PR lo pasa, propón dividirlo en PRs encadenados antes de abrirlo: un PR gigante vuelve al tech lead y espera.
5. **Commits**: Conventional Commits en español, sin atribución a IA.
6. **Descripción** en español con emojis:

   ```markdown
   ## 🎯 Qué resuelve
   <tarea de Linear (AI-123) y objetivo en una frase>

   ## 🛠️ Cambios
   - ...

   ## ✅ Cómo se probó
   - <comandos y resultado>

   ## ⚠️ Riesgos
   - <migraciones, permisos, datos, despliegue; "ninguno" si no hay>
   ```

7. Abre el PR **listo para revisión** (no borrador) y pide revisión al tech lead (`gh pr create ... --reviewer <usuario>`), solo después de confirmarlo con el usuario. El usuario de GitHub del tech lead está en `review.techLead` de `sq config show`; si viene vacío, pregúntaselo al usuario y sugiérele guardarlo (`review.tech_lead` en `~/.squadron/squadron.yaml`). Pide la revisión **a la persona**, no a un equipo: la squad solo toma los pedidos directos. La squad no revisa mientras los checks de CI sigan corriendo o estén en rojo.
8. **Después de la revisión**: corrige lo marcado con 🛑 y ⚠️ y sube los commits al mismo PR. La squad lo vuelve a revisar sola; no hace falta pedir revisión otra vez.
