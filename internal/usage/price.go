package usage

import "fmt"

// Price es lo que cobra un modelo, en dólares por millón de tokens. sq no
// trae precios de fábrica: cambian seguido y un precio inventado haría que
// el tope de gasto mienta. Se copian de la página oficial de cada proveedor.
type Price struct {
	Input  float64 `yaml:"input" json:"input"`
	Cached float64 `yaml:"cached" json:"cached"`
	Output float64 `yaml:"output" json:"output"`
}

func (p Price) Validate() error {
	if p.Input < 0 || p.Cached < 0 || p.Output < 0 {
		return fmt.Errorf("los precios no pueden ser negativos")
	}
	if p.Input == 0 && p.Output == 0 {
		return fmt.Errorf("faltan input y output")
	}
	return nil
}

// Cost calcula el costo en dólares de un consumo.
func (p Price) Cost(input, cached, output int64) float64 {
	return (float64(input)*p.Input + float64(cached)*p.Cached + float64(output)*p.Output) / 1e6
}
