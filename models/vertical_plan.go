package models

import (
	"math"
	"strings"
	"time"
)

// ============================================
// PLANES POR GIRO (index → "Software para tu giro")
// Se editan desde el panel admin (/admin/plans). Cada plan guarda su
// precio y sus costos (Railway, bucket, Stripe, CFDI) para saber cuánto
// se gana por cliente.
// ============================================

// VerticalPlan — plan de Attomos para un giro (ópticas, dentales, ...).
//
// PriceMode: "auto"   → precio = software + hosting (infra × (1+margen) + fee)
//
//	"manual" → precio = PriceMXN tal cual
type VerticalPlan struct {
	ID          uint   `gorm:"primaryKey" json:"id"`
	Slug        string `gorm:"size:60;uniqueIndex;not null" json:"slug"` // "optica" — decide qué mockup se muestra
	Giro        string `gorm:"size:80;not null" json:"giro"`             // "Ópticas" — texto de la pestaña
	Name        string `gorm:"size:120;not null" json:"name"`            // "Attomos para Ópticas"
	Description string `gorm:"type:text" json:"description"`
	Features    string `gorm:"type:text" json:"features"` // una característica por línea
	Badge       string `gorm:"size:60" json:"badge"`
	// Imagen opcional del software en la PC. Vacía = mockup HTML del giro.
	PreviewImageURL string `gorm:"size:600" json:"previewImageUrl"`
	Active          bool   `gorm:"default:true" json:"active"`
	SortOrder       int    `gorm:"default:0" json:"sortOrder"`

	// ── Precio ───────────────────────────────────────────
	PriceMode   string  `gorm:"size:10;default:auto" json:"priceMode"`
	SoftwareMXN float64 `json:"softwareMxn"` // suscripción de Attomos (lo que cobras por el software)
	PriceMXN    float64 `json:"priceMxn"`    // precio manual
	RoundTo9    bool    `gorm:"default:true" json:"roundTo9"`

	// ── Costos (los pagas tú) ────────────────────────────
	RailwayUSD     float64 `json:"railwayUsd"`     // consumo de Railway del cliente al mes
	BucketGB       float64 `json:"bucketGb"`       // GB guardados en el bucket
	BucketUSDPerGB float64 `json:"bucketUsdPerGb"` // $0.015 USD por GB al mes
	OtherCostsMXN  float64 `json:"otherCostsMxn"`  // Meta, dominio, etc.
	ExchangeRate   float64 `json:"exchangeRate"`   // MXN por USD

	// ── Margen y comisiones ──────────────────────────────
	MarginPct      float64 `json:"marginPct"`      // margen sobre la infraestructura
	FeeMXN         float64 `json:"feeMxn"`         // fee fijo (cubre Stripe, CFDI y tu tiempo)
	StripePct      float64 `json:"stripePct"`      // 3.6
	StripeFixedMXN float64 `json:"stripeFixedMxn"` // 3
	StripeIVAPct   float64 `json:"stripeIvaPct"`   // 16 (IVA sobre la comisión)
	CFDIMXN        float64 `json:"cfdiMxn"`        // timbre por factura

	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (VerticalPlan) TableName() string { return "vertical_plans" }

// VerticalPlanCalc — resultado del cálculo (todo en MXN al mes).
type VerticalPlanCalc struct {
	RailwayMXN   float64 `json:"railwayMxn"`
	BucketMXN    float64 `json:"bucketMxn"`
	InfraMXN     float64 `json:"infraMxn"`     // Railway + bucket
	MarginMXN    float64 `json:"marginMxn"`    // margen sobre la infra
	HostingMXN   float64 `json:"hostingMxn"`   // infra + margen + fee
	AutoPriceMXN float64 `json:"autoPriceMxn"` // software + hosting (redondeado si aplica)
	PriceMXN     float64 `json:"priceMxn"`     // lo que paga el cliente
	StripeMXN    float64 `json:"stripeMxn"`
	CFDIMXN      float64 `json:"cfdiMxn"`
	TotalCostMXN float64 `json:"totalCostMxn"` // todo lo que sale de tu bolsa
	NetMXN       float64 `json:"netMxn"`       // lo que te queda
	NetPct       float64 `json:"netPct"`       // ganancia / precio
}

// FeatureList regresa las características, una por línea, sin vacías.
func (p VerticalPlan) FeatureList() []string {
	var out []string
	for _, line := range strings.Split(p.Features, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// Calc calcula el precio y la ganancia con el consumo de Railway guardado.
func (p VerticalPlan) Calc() VerticalPlanCalc {
	return p.CalcWithRailway(p.RailwayUSD)
}

// CalcWithRailway calcula con otro consumo de Railway (escenarios).
// Debe dar lo mismo que calc() en static/js/admin/admin-plans.js.
func (p VerticalPlan) CalcWithRailway(railwayUSD float64) VerticalPlanCalc {
	var c VerticalPlanCalc
	tc := p.ExchangeRate
	c.RailwayMXN = railwayUSD * tc
	c.BucketMXN = p.BucketGB * p.BucketUSDPerGB * tc
	c.InfraMXN = c.RailwayMXN + c.BucketMXN
	c.MarginMXN = c.InfraMXN * p.MarginPct / 100
	c.HostingMXN = c.InfraMXN + c.MarginMXN + p.FeeMXN

	c.AutoPriceMXN = p.SoftwareMXN + c.HostingMXN
	if p.RoundTo9 {
		c.AutoPriceMXN = RoundUpTo9(c.AutoPriceMXN)
	}
	if p.PriceMode == "manual" {
		c.PriceMXN = p.PriceMXN
	} else {
		c.PriceMXN = c.AutoPriceMXN
	}

	if c.PriceMXN > 0 {
		c.StripeMXN = (c.PriceMXN*p.StripePct/100 + p.StripeFixedMXN) * (1 + p.StripeIVAPct/100)
	}
	c.CFDIMXN = p.CFDIMXN
	c.TotalCostMXN = c.InfraMXN + c.StripeMXN + c.CFDIMXN + p.OtherCostsMXN
	c.NetMXN = c.PriceMXN - c.TotalCostMXN
	if c.PriceMXN > 0 {
		c.NetPct = c.NetMXN / c.PriceMXN * 100
	}
	return c
}

// RoundUpTo9 sube el precio al siguiente número que termina en 9
// (480.42 → 489, 489 → 489, 490 → 499).
func RoundUpTo9(x float64) float64 {
	if x <= 0 {
		return 0
	}
	n := math.Ceil(x)
	r := math.Floor(n/10)*10 + 9
	if r < n {
		r += 10
	}
	return r
}

// DefaultOpticaPlan — plan inicial de ópticas (se crea si la tabla está vacía).
// Costos: Railway $5 USD, 1 GB de bucket a $0.015, dólar a $20,
// 40 % de margen, $40 de fee, Stripe 3.6 % + $3 + IVA, CFDI $2.
func DefaultOpticaPlan() VerticalPlan {
	return VerticalPlan{
		Slug:        "optica",
		Giro:        "Ópticas",
		Name:        "Attomos para Ópticas",
		Description: "Todo tu negocio en un solo lugar: recepción, optometría, laboratorio, inventario y un agente de WhatsApp que agenda y cobra por ti.",
		Features: strings.Join([]string{
			"Recepción con punto de venta y citas",
			"Examen de la vista e historial clínico",
			"Órdenes y tablero de laboratorio",
			"Inventario de armazones y micas",
			"Agente de WhatsApp que agenda y cobra",
			"Usuarios por rol para tu equipo",
			"Hosting, mantenimiento y factura (CFDI)",
		}, "\n"),
		Badge:          "Nuevo",
		Active:         true,
		PriceMode:      "auto",
		SoftwareMXN:    300,
		RoundTo9:       true,
		RailwayUSD:     5,
		BucketGB:       1,
		BucketUSDPerGB: 0.015,
		ExchangeRate:   20,
		MarginPct:      40,
		FeeMXN:         40,
		StripePct:      3.6,
		StripeFixedMXN: 3,
		StripeIVAPct:   16,
		CFDIMXN:        2,
	}
}
