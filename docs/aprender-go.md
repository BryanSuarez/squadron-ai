# Aprender Go con SquadronAI

Una ruta corta por el código, pensada para quien viene de TypeScript. Cada
punto apunta a un archivo real del repo.

## 1. Paquetes y visibilidad

- Cada carpeta es un paquete. `internal/` solo lo puede importar este módulo:
  es la forma de Go de decir "esto no es API pública".
- Lo que empieza con mayúscula se exporta (`Resolve`); con minúscula es
  privado al paquete (`match`). No hay `export` ni `private`.
- Ver: `internal/models/models.go`.

## 2. Structs y etiquetas en lugar de interfaces de TS

- Un `struct` con etiquetas `json:"..."` o `yaml:"..."` define cómo se
  serializa. Es lo más parecido a un `type` de TS con su esquema.
- Los campos que no declaras simplemente se ignoran al leer JSON.
- Ver: `Catalog` en `internal/models/models.go` y `Config` en
  `internal/config/config.go`.

## 3. Errores como valores

- No hay excepciones: las funciones devuelven `(valor, error)` y se revisa
  `if err != nil` en cada paso.
- `fmt.Errorf("contexto: %w", err)` envuelve el error sin perder el original;
  luego `errors.Is(err, ErrNotFound)` lo reconoce a través de las capas.
- `errors.Join` junta varios errores: así `config.Validate` reporta todos los
  problemas de una vez.
- Ver: `internal/store/store.go` (`ErrNotFound`) e `internal/config/config.go`.

## 4. Interfaces implícitas

- Un tipo cumple una interfaz solo por tener sus métodos; no se declara
  `implements`.
- `querier` en `internal/store/store.go` lo cumplen tanto `*sql.DB` como
  `*sql.Tx`, y por eso la misma consulta sirve dentro y fuera de una
  transacción.

## 5. `defer` y recursos

- `defer x.Close()` se ejecuta al salir de la función, pase lo que pase.
- `defer tx.Rollback()` después de abrir una transacción es seguro: si ya hubo
  `Commit`, no hace nada. Ver `MoveTask`.

## 6. `context.Context`

- Viaja como primer parámetro y permite cancelar operaciones. En
  `cmd/sq/main.go`, Ctrl+C cancela el contexto y todo lo que lo usa se
  detiene limpio.

## 7. Pruebas en tabla

- Un slice de casos y un `for` con `t.Run(nombre, ...)`. Agregar un caso es
  agregar una línea.
- Las pruebas viven junto al código (`*_test.go`) y se corren con
  `go test ./...`.
- Ver: `internal/policy/policy_test.go`.

## 8. `embed`

- `//go:embed schema.sql` mete el archivo dentro del binario al compilar: un
  solo ejecutable, sin archivos sueltos. Ver `internal/store/store.go`.

## Para practicar

1. Agrega una regla a la política (por ejemplo, escalar si el PR no tiene
   pruebas) con su caso en `policy_test.go`.
2. Agrega un comando nuevo, `task stats`, que muestre costo y pasos por rol, leyendo la tabla
   `steps`.
3. Corre `make check` y deja todo en verde.
