package models

import (
	"math"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// ============================================
// PLANES POR GIRO (index → "Software para tu giro")
// Se editan desde el panel admin (/admin/plans). Cada plan guarda su
// precio y sus costos (Railway, bucket, Stripe) para saber cuánto se
// gana por cliente. El plan es solo el software: el agente de WhatsApp
// no va incluido.
// ============================================

// VerticalPlan — plan de Attomos para un giro (ópticas, dentales, ...).
//
// El precio del plan (PriceMXN) lo escribe el admin e incluye RailwayUSD de
// hosting al mes. Lo que el cliente gaste de más se cobra aparte cada mes con
// MarginPct (UsageExtras). PriceMode "auto", SoftwareMXN y FeeMXN quedan de
// la versión anterior; los planes viejos se pasan a precio fijo al arrancar
// (FixPriceMode).
//
// El almacenamiento se cobra aparte, por GB usado (StoragePriceUSDPerGB).
type VerticalPlan struct {
	ID          uint   `gorm:"primaryKey" json:"id"`
	Slug        string `gorm:"size:60;uniqueIndex;not null" json:"slug"` // "optica" — decide qué mockup se muestra
	Giro        string `gorm:"size:80;not null" json:"giro"`             // "Ópticas" — texto de la pestaña
	Name        string `gorm:"size:120;not null" json:"name"`            // "Attomos para Ópticas"
	Description string `gorm:"type:text" json:"description"`
	// Una característica por línea. Las líneas que empiezan con "-" son el
	// detalle de la característica de arriba (se ven con el botón "+").
	Features string `gorm:"type:text" json:"features"`
	Badge    string `gorm:"size:60" json:"badge"`
	// Video de YouTube que se ve en la PC del index. Vacío = mockup HTML del giro.
	PreviewVideoURL string `gorm:"size:600" json:"previewVideoUrl"`
	Active          bool   `gorm:"default:true" json:"active"`
	SortOrder       int    `gorm:"default:0" json:"sortOrder"`

	// ── Precio ───────────────────────────────────────────
	PriceMode   string  `gorm:"size:10;default:auto" json:"priceMode"`
	SoftwareMXN float64 `json:"softwareMxn"`                   // suscripción de Attomos (lo que cobras por el software)
	PriceMXN    float64 `json:"priceMxn"`                      // precio manual
	RoundTo9    bool    `gorm:"default:false" json:"roundTo9"` // ya no se usa: el precio es exacto

	// ── Costos (los pagas tú) ────────────────────────────
	RailwayUSD     float64 `json:"railwayUsd"`     // consumo de Railway del cliente al mes
	BucketGB       float64 `json:"bucketGb"`       // GB que guarda el cliente en el bucket
	BucketUSDPerGB float64 `json:"bucketUsdPerGb"` // lo que te cobra Railway: $0.015 USD por GB al mes
	OtherCostsMXN  float64 `json:"otherCostsMxn"`  // dominio, etc.
	ExchangeRate   float64 `json:"exchangeRate"`   // MXN por USD

	// ── Almacenamiento (lo cobras tú, por GB usado) ──────
	StoragePriceUSDPerGB float64 `gorm:"default:0.02" json:"storagePriceUsdPerGb"` // $0.020 USD por GB al mes

	// ── Margen y comisiones ──────────────────────────────
	MarginPct      float64 `json:"marginPct"`      // margen sobre Railway
	FeeMXN         float64 `json:"feeMxn"`         // fee fijo (cubre Stripe y tu tiempo)
	StripePct      float64 `json:"stripePct"`      // 3.6
	StripeFixedMXN float64 `json:"stripeFixedMxn"` // 3
	StripeIVAPct   float64 `json:"stripeIvaPct"`   // 16 (IVA sobre la comisión)

	// Producto de Stripe al que se cuelgan las suscripciones de este plan
	// (se crea solo en el primer pago).
	StripeProductID string `gorm:"size:100" json:"-"`

	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (VerticalPlan) TableName() string { return "vertical_plans" }

// PlanFeature — una característica y su detalle ("+ ver más").
type PlanFeature struct {
	Title   string   `json:"title"`
	Details []string `json:"details"`
}

// VerticalPlanCalc — resultado del cálculo (todo en MXN al mes).
type VerticalPlanCalc struct {
	RailwayMXN       float64 `json:"railwayMxn"`       // lo que te cobra Railway por el hosting
	RailwayMarginMXN float64 `json:"railwayMarginMxn"` // margen sobre Railway
	HostingMXN       float64 `json:"hostingMxn"`       // Railway + margen + fee
	AutoPriceMXN     float64 `json:"autoPriceMxn"`     // software + hosting (redondeado si aplica)
	PriceMXN         float64 `json:"priceMxn"`         // precio del plan (el del index)
	StorageChargeMXN float64 `json:"storageChargeMxn"` // lo que cobras de almacenamiento
	BucketCostMXN    float64 `json:"bucketCostMxn"`    // lo que te cobra Railway del bucket
	ChargeMXN        float64 `json:"chargeMxn"`        // total al cliente: plan + almacenamiento
	StripeMXN        float64 `json:"stripeMxn"`
	TotalCostMXN     float64 `json:"totalCostMxn"` // todo lo que sale de tu bolsa
	NetMXN           float64 `json:"netMxn"`       // lo que te queda
	NetPct           float64 `json:"netPct"`       // ganancia / total cobrado
}

// FeatureList regresa las características con su detalle.
func (p VerticalPlan) FeatureList() []PlanFeature {
	var out []PlanFeature
	for _, line := range strings.Split(p.Features, "\n") {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		if strings.HasPrefix(s, "-") || strings.HasPrefix(s, "•") {
			detail := strings.TrimSpace(strings.TrimLeft(s, "-•"))
			if detail != "" && len(out) > 0 {
				out[len(out)-1].Details = append(out[len(out)-1].Details, detail)
			}
			continue
		}
		out = append(out, PlanFeature{Title: s})
	}
	return out
}

// FeatureTitles — solo los títulos (para el resumen del checkout).
func (p VerticalPlan) FeatureTitles() []string {
	list := p.FeatureList()
	out := make([]string, 0, len(list))
	for _, f := range list {
		out = append(out, f.Title)
	}
	return out
}

var youtubeIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

// YouTubeID saca el ID del video de una liga de YouTube:
// youtube.com/watch?v=ID, youtu.be/ID, /embed/ID, /shorts/ID, /live/ID.
// Regresa "" si la liga no es de YouTube o no trae un ID válido.
func YouTubeID(link string) string {
	link = strings.TrimSpace(link)
	if link == "" {
		return ""
	}
	if !strings.Contains(link, "://") {
		link = "https://" + link
	}
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	host = strings.TrimPrefix(host, "m.")
	var id string
	switch host {
	case "youtu.be":
		id = strings.Trim(u.Path, "/")
	case "youtube.com", "youtube-nocookie.com", "music.youtube.com":
		if v := u.Query().Get("v"); v != "" {
			id = v
		} else {
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(parts) == 2 && (parts[0] == "embed" || parts[0] == "shorts" || parts[0] == "live" || parts[0] == "v") {
				id = parts[1]
			}
		}
	}
	if !youtubeIDRe.MatchString(id) {
		return ""
	}
	return id
}

// StoragePriceMXNPerGB — precio del almacenamiento al cliente en pesos.
func (p VerticalPlan) StoragePriceMXNPerGB() float64 {
	return p.StoragePriceUSDPerGB * p.ExchangeRate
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
	c.RailwayMarginMXN = c.RailwayMXN * p.MarginPct / 100
	c.HostingMXN = c.RailwayMXN + c.RailwayMarginMXN + p.FeeMXN

	// Precio exacto (sin redondeos), a centavos.
	c.AutoPriceMXN = math.Round((p.SoftwareMXN+c.HostingMXN)*100) / 100
	if p.PriceMode == "manual" {
		c.PriceMXN = p.PriceMXN
	} else {
		c.PriceMXN = c.AutoPriceMXN
	}

	c.StorageChargeMXN = p.BucketGB * p.StoragePriceUSDPerGB * tc
	c.BucketCostMXN = p.BucketGB * p.BucketUSDPerGB * tc
	c.ChargeMXN = c.PriceMXN + c.StorageChargeMXN

	if c.ChargeMXN > 0 {
		c.StripeMXN = (c.ChargeMXN*p.StripePct/100 + p.StripeFixedMXN) * (1 + p.StripeIVAPct/100)
	}
	c.TotalCostMXN = c.RailwayMXN + c.BucketCostMXN + c.StripeMXN
	c.NetMXN = c.ChargeMXN - c.TotalCostMXN
	if c.ChargeMXN > 0 {
		c.NetPct = c.NetMXN / c.ChargeMXN * 100
	}
	return c
}

// UsageExtras — lo que se suma a la factura del mes según el consumo real.
type UsageExtras struct {
	IncludedUSD float64 // Railway que ya viene en el precio del plan
	ExcessUSD   float64 // lo que pasó de lo incluido
	ExcessMXN   float64 // excedente con margen y tipo de cambio
	StorageMXN  float64 // GB guardados × precio al cliente
	TotalMXN    float64
}

// UsageExtras calcula el cobro extra de un mes: el hosting que pasó de lo
// incluido en el plan (RailwayUSD), con el mismo margen del plan, y el
// almacenamiento por GB. Los montos se redondean a centavos.
func (p VerticalPlan) UsageExtras(railwayUSD, bucketGB float64) UsageExtras {
	e := UsageExtras{IncludedUSD: p.RailwayUSD}
	if railwayUSD > p.RailwayUSD {
		e.ExcessUSD = railwayUSD - p.RailwayUSD
	}
	e.ExcessMXN = roundCents(e.ExcessUSD * p.ExchangeRate * (1 + p.MarginPct/100))
	e.StorageMXN = roundCents(bucketGB * p.StoragePriceUSDPerGB * p.ExchangeRate)
	e.TotalMXN = e.ExcessMXN + e.StorageMXN
	return e
}

// FixPriceMode pasa un plan del cálculo automático anterior a precio fijo,
// con el mismo precio que ya tenía. Regresa true si cambió.
func (p *VerticalPlan) FixPriceMode() bool {
	if p.PriceMode == "manual" && p.PriceMXN > 0 {
		return false
	}
	p.PriceMXN = p.Calc().PriceMXN
	p.PriceMode = "manual"
	return true
}

// BreakEvenMXN — precio mínimo del plan para no perder en un mes con el
// consumo incluido: cubre Railway, el bucket y la comisión de Stripe.
func (p VerticalPlan) BreakEvenMXN() float64 {
	tc := p.ExchangeRate
	iva := 1 + p.StripeIVAPct/100
	storage := p.BucketGB * p.StoragePriceUSDPerGB * tc
	costs := p.RailwayUSD*tc + p.BucketGB*p.BucketUSDPerGB*tc + p.StripeFixedMXN*iva
	keep := 1 - p.StripePct/100*iva
	if keep <= 0 {
		return 0
	}
	return roundCents(math.Max(0, costs/keep-storage))
}

func roundCents(v float64) float64 { return math.Round(v*100) / 100 }

// ── Textos del plan de ópticas ──────────────────────────

// OpticaDescription — descripción del plan de ópticas.
const OpticaDescription = "El sistema completo de tu óptica: recepción con punto de venta, citas, optometría, laboratorio e inventario, con usuarios ilimitados para tu equipo."

// OpticaFeatures — características y su detalle (las líneas con "-").
var OpticaFeatures = strings.Join([]string{
	"Recepción con punto de venta",
	"- Cobra con tarjeta, efectivo, transferencia, vales o cheque",
	"- Ventas a crédito con abonos y saldo de cada cliente",
	"- Tickets para imprimir en ticketera o compartir",
	"- Corte de caja con conteo de efectivo, propinas y entradas o salidas de caja",
	"- Reportes de ventas y de cortes para exportar",
	"Citas",
	"- Agenda por día y en calendario, con tipos de cita",
	"- Página para que tus clientes agenden solos",
	"- Liga para que tu cliente rastree su pedido",
	"- Marca asistencia o cancelación y programa la próxima revisión (3, 6 o 12 meses)",
	"- Reporte de citas para exportar",
	"Optometría: examen de la vista e historial clínico",
	"- Expediente de cada paciente con antecedentes e historial clínico",
	"- Exámenes con graduación (esfera, cilindro y eje)",
	"- Plantillas de examen a tu medida",
	"- Compara los exámenes anteriores del paciente",
	"- Ventas pendientes de mandar a laboratorio",
	"- Garantías y reparaciones",
	"Laboratorio",
	"- Tablero de órdenes por etapas, cada una con su color",
	"- Avanza las órdenes con un clic o con escáner",
	"- Fechas de entrega: hoy, mañana o estimada",
	"- Marca cuando el pedido está listo para recoger y cuando se entrega",
	"Inventario de armazones y micas",
	"- Artículos por categoría y tipo de armazón (oftálmico o sol, color, material)",
	"- Precios y promociones por grupo de artículos",
	"- Ajustes de existencia e historial de movimientos",
	"- Conteo físico con escáner y comparación contra el sistema",
	"- Impresión de etiquetas y números de rastreo",
	"Usuarios ilimitados por rol",
	"- Crea todos los usuarios que necesite tu equipo, sin costo extra",
	"- Cada rol ve solo lo suyo: Recepción, Optometría, Laboratorio o Inventario",
	"- Bitácora con la actividad de todo el equipo",
	"Hosting y mantenimiento incluidos",
	"- Tu sistema en la nube, desde cualquier computadora",
	"- Actualizaciones y soporte sin costo extra",
	"- El almacenamiento de fotos y archivos se cobra aparte, por GB usado",
}, "\n")

// Textos de la primera versión (mencionaban el bot y el CFDI). Si el plan
// sigue con estos, el seed los cambia por los nuevos.
const opticaDescriptionV1 = "Todo tu negocio en un solo lugar: recepción, optometría, laboratorio, inventario y un agente de WhatsApp que agenda y cobra por ti."

var opticaFeaturesV1 = strings.Join([]string{
	"Recepción con punto de venta y citas",
	"Examen de la vista e historial clínico",
	"Órdenes y tablero de laboratorio",
	"Inventario de armazones y micas",
	"Agente de WhatsApp que agenda y cobra",
	"Usuarios por rol para tu equipo",
	"Hosting, mantenimiento y factura (CFDI)",
}, "\n")

// UpgradeOpticaTexts cambia la descripción y las características de la
// primera versión por las nuevas. Regresa true si cambió algo.
func (p *VerticalPlan) UpgradeOpticaTexts() bool {
	changed := false
	if strings.TrimSpace(p.Description) == opticaDescriptionV1 {
		p.Description = OpticaDescription
		changed = true
	}
	if strings.TrimSpace(p.Features) == opticaFeaturesV1 {
		p.Features = OpticaFeatures
		changed = true
	}
	return changed
}

// DefaultOpticaPlan — plan inicial de ópticas (se crea si la tabla está vacía).
// Costos: Railway $5 USD, 1 GB de bucket ($0.015 costo, $0.020 al cliente),
// dólar a $20, 40 % de margen, $40 de fee, Stripe 3.6 % + $3 + IVA.
func DefaultOpticaPlan() VerticalPlan {
	return VerticalPlan{
		Slug:                 "optica",
		Giro:                 "Ópticas",
		Name:                 "Attomos para Ópticas",
		Description:          OpticaDescription,
		Features:             OpticaFeatures,
		Badge:                "Nuevo",
		Active:               true,
		PriceMode:            "manual",
		PriceMXN:             325,
		RoundTo9:             false,
		RailwayUSD:           5,
		BucketGB:             1,
		BucketUSDPerGB:       0.015,
		StoragePriceUSDPerGB: 0.02,
		ExchangeRate:         20,
		MarginPct:            10,
		StripePct:            3.6,
		StripeFixedMXN:       3,
		StripeIVAPct:         16,
	}
}
