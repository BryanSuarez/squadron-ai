// Package squadron expone los archivos que viajan dentro del binario sq: las
// instrucciones de cada rol, los contratos de respuesta, las skills, las
// plantillas para los repos del equipo y la configuración por defecto.
package squadron

import "embed"

// templates lleva "all:" porque incluye carpetas que empiezan con punto en
// su destino pero no aquí; se embebe entera.
//
//go:embed roles contracts skills all:templates
var Files embed.FS

// DefaultConfig son los valores por defecto sobre los que se aplica el
// squadron.yaml de cada dev.
//
//go:embed squadron.example.yaml
var DefaultConfig []byte
