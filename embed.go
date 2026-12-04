// Package squadron expone los archivos que viajan dentro del binario sq: las
// instrucciones de cada rol, los contratos de respuesta, las skills y la
// configuración por defecto.
package squadron

import "embed"

//go:embed roles contracts skills
var Files embed.FS

// DefaultConfig son los valores por defecto sobre los que se aplica el
// squadron.yaml de cada dev.
//
//go:embed squadron.example.yaml
var DefaultConfig []byte
