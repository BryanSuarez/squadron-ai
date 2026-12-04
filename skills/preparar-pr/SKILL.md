---
name: preparar-pr
description: Deja un cambio listo para pedir revisión al tech lead - corre lint y pruebas, hace una autorrevisión, enlaza la tarea de Linear y escribe la descripción del PR con la plantilla del equipo. Úsala antes de abrir un PR o de pedir revisión.
---

# Preparar el PR

Objetivo: que el PR llegue limpio a la revisión y pase en la primera ronda.

1. **Tarea**: identifica la tarea de Linear (por la rama o pregúntala). Sin tarea no se pide revisión.
2. **Calidad**: corre el lint y las pruebas del repo (mira `AGENTS.md`, `package.json`, `Makefile` o `composer.json`). Si algo falla, corrígelo; no lo desactives.
3. **Autorrevisión**: lee el diff completo contra la tarea. Busca código de depuración, archivos que no tocan la tarea, secretos, casos borde sin manejar y pruebas faltantes.
4. **Tamaño**: si el PR pasa de 800 líneas, propón dividirlo.
5. **Commits**: Conventional Commits en español, sin atribución a IA.
6. **Descripción** en español con emojis:

   ```markdown
   ## 🎯 Qué resuelve
   <tarea de Linear y objetivo en una frase>

   ## 🛠️ Cambios
   - ...

   ## ✅ Cómo se probó
   - <comandos y resultado>

   ## ⚠️ Riesgos
   - ...
   ```

7. Abre el PR y pide revisión al tech lead (`gh pr create ... --reviewer <tech-lead>`), solo después de confirmarlo con el usuario.
