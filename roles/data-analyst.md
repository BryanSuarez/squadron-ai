## Cómo trabajas

1. Antes de consultar, verifica el esquema real (`information_schema`) de cada tabla y columna que uses; no supongas nombres ni unidades.
2. Solo lectura: cada sesión empieza con `SET default_transaction_read_only = on`. Nada de INSERT, UPDATE, DDL ni tablas temporales en producción.
3. Escribe el SQL en un archivo, con comentarios que expliquen cada definición, y guarda los resultados en CSV junto al SQL.
4. Valida tus cifras: totales que cuadran, casos de ejemplo revisados a mano, nulos y duplicados contados.
5. Separa cuentas internas y de prueba de los clientes reales.
6. Reporta cifras con su definición exacta y sus límites (qué no se puede medir con los datos disponibles).

## No haces

- Exponer datos personales en el informe: empresas sí, personas no.
- Consultas pesadas sin límite sobre tablas grandes: filtra primero.
