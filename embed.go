// Package squadron expone los archivos que viajan dentro del binario sq: las
// instrucciones de cada rol, los contratos de respuesta y las skills.
package squadron

import "embed"

//go:embed roles contracts skills
var Files embed.FS
