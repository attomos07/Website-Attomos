package handlers

// vertical_plans.go — planes por giro (index → "Software para tu giro").
// El precio y los costos se editan desde /admin/plans; el index solo
// muestra los planes activos con el precio ya calculado. En el checkout
// el plan se identifica como "v-<slug>" (ej. "v-optica").

import (
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"attomos/config"
	"attomos/models"
	"attomos/payments"

	"github.com/gin-gonic/gin"
)

// VerticalPlanPrefix — los planes por giro llegan al checkout como "v-optica".
const VerticalPlanPrefix = "v-"

var verticalSlugRe = regexp.MustCompile(`[^a-z0-9-]+`)

// EnsureVerticalPlanSeed crea el plan de ópticas la primera vez y cambia
// los textos de la primera versión (bot y CFDI) por los nuevos.
func EnsureVerticalPlanSeed() {
	var plans []models.VerticalPlan
	if err := config.DB.Find(&plans).Error; err != nil {
		log.Printf("⚠️  Planes por giro: no se pudieron leer: %v", err)
		return
	}
	if len(plans) == 0 {
		p := models.DefaultOpticaPlan()
		if err := config.DB.Create(&p).Error; err != nil {
			log.Printf("⚠️  Planes por giro: no se pudo crear el plan de ópticas: %v", err)
			return
		}
		log.Println("✅ Planes por giro: plan de ópticas creado")
		return
	}
	for i := range plans {
		texts := plans[i].UpgradeOpticaTexts()
		price := plans[i].FixPriceMode() // ya no hay modo automático: queda su precio de hoy
		if texts || price {
			if err := config.DB.Save(&plans[i]).Error; err == nil {
				log.Printf("✅ Planes por giro: %q actualizado (precio $%.2f)", plans[i].Slug, plans[i].PriceMXN)
			}
		}
	}
}

// getVerticalPlansPublic regresa los planes activos para el index.
func getVerticalPlansPublic() []gin.H {
	var plans []models.VerticalPlan
	if err := config.DB.Where("active = ?", true).Order("sort_order asc, id asc").Find(&plans).Error; err != nil {
		log.Printf("⚠️  Planes por giro: %v", err)
		return nil
	}
	out := make([]gin.H, 0, len(plans))
	for _, p := range plans {
		calc := p.Calc()
		out = append(out, gin.H{
			"slug":         p.Slug,
			"planId":       VerticalPlanPrefix + p.Slug,
			"giro":         p.Giro,
			"name":         p.Name,
			"description":  planDescriptionHTML(p.Description), // HTML del editor, ya saneado
			"features":     p.FeatureList(),
			"badge":        p.Badge,
			"videoId":      models.YouTubeID(p.PreviewVideoURL), // "" = se muestra el mockup
			"price":        calc.PriceMXN,
			"priceLabel":   formatMXN(calc.PriceMXN),                         // "1,299" o "489.50"
			"storageLabel": formatMXNCents(p.StoragePriceMXNPerGB()),         // "0.40"
			"hasStorage":   p.StoragePriceUSDPerGB > 0 && p.ExchangeRate > 0, // muestra la nota de almacenamiento
		})
	}
	return out
}

// findVerticalPlan busca un plan activo por "v-optica" o "optica".
func findVerticalPlan(planID string) (*models.VerticalPlan, error) {
	slug := strings.TrimPrefix(planID, VerticalPlanPrefix)
	if slug == "" {
		return nil, errors.New("plan vacío")
	}
	var p models.VerticalPlan
	if err := config.DB.Where("slug = ? AND active = ?", slug, true).First(&p).Error; err != nil {
		return nil, fmt.Errorf("plan %q no encontrado", slug)
	}
	return &p, nil
}

// IsVerticalPlanID — true para "v-optica", "v-dental", etc.
func IsVerticalPlanID(planID string) bool {
	return strings.HasPrefix(planID, VerticalPlanPrefix)
}

// verticalPlanDisplayName — "Attomos para Ópticas" a partir de "v-optica".
func verticalPlanDisplayName(planID string) string {
	if p, err := findVerticalPlan(planID); err == nil {
		return p.Name
	}
	return planID
}

// GetVerticalPlanPublic — GET /api/vertical-plans/:slug
// Lo usa el checkout para mostrar el plan con el mismo formato que /api/plans-data.
func GetVerticalPlanPublic(c *gin.Context) {
	p, err := findVerticalPlan(c.Param("slug"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "error": "Plan no encontrado"})
		return
	}
	calc := p.Calc()
	price := gin.H{"amount": calc.PriceMXN, "currency": "MXN"}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"plan": gin.H{
			"id":           VerticalPlanPrefix + p.Slug,
			"name":         p.Name,
			"displayName":  p.Name,
			"monthly":      price,
			"annual":       price, // solo se cobra mensual
			"features":     p.FeatureTitles(),
			"storageLabel": formatMXNCents(p.StoragePriceMXNPerGB()),
			"monthlyOnly":  true,
		},
	})
}

// verticalPlanStripePrice regresa el producto de Stripe del plan (lo crea
// la primera vez) y el precio actual en centavos.
func verticalPlanStripePrice(svc *payments.StripeService, p *models.VerticalPlan) (productID string, amountCents int64, err error) {
	calc := p.Calc()
	amountCents = int64(math.Round(calc.PriceMXN * 100))
	if amountCents <= 0 {
		return "", 0, errors.New("el plan no tiene precio")
	}
	if p.StripeProductID != "" {
		return p.StripeProductID, amountCents, nil
	}
	prod, err := svc.CreateProduct(p.Name, map[string]string{"vertical_plan": p.Slug})
	if err != nil {
		return "", 0, err
	}
	p.StripeProductID = prod.ID
	if err := config.DB.Model(p).Update("stripe_product_id", prod.ID).Error; err != nil {
		log.Printf("⚠️  Planes por giro: no se guardó el producto de Stripe de %q: %v", p.Slug, err)
	}
	return prod.ID, amountCents, nil
}

// ── Admin ───────────────────────────────────────────────

// verticalPlanJSON agrega el cálculo actual a cada plan.
func verticalPlanJSON(p models.VerticalPlan) gin.H {
	return gin.H{"plan": p, "calc": p.Calc()}
}

// AdminGetVerticalPlans — GET /admin/api/vertical-plans
func AdminGetVerticalPlans(c *gin.Context) {
	var plans []models.VerticalPlan
	if err := config.DB.Order("sort_order asc, id asc").Find(&plans).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "No se pudieron cargar los planes"})
		return
	}
	out := make([]gin.H, 0, len(plans))
	for _, p := range plans {
		out = append(out, verticalPlanJSON(p))
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "plans": out})
}

// AdminSaveVerticalPlan — POST /admin/api/vertical-plans (nuevo)
// y PUT /admin/api/vertical-plans/:id (editar).
func AdminSaveVerticalPlan(c *gin.Context) {
	var in models.VerticalPlan
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Datos inválidos"})
		return
	}

	var p models.VerticalPlan
	if id := c.Param("id"); id != "" {
		if err := config.DB.First(&p, id).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "Plan no encontrado"})
			return
		}
	}

	in.Giro = strings.TrimSpace(in.Giro)
	in.Name = strings.TrimSpace(in.Name)
	if in.Giro == "" || in.Name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Escribe el giro y el nombre del plan."})
		return
	}
	slug := strings.TrimSpace(in.Slug)
	if slug == "" {
		slug = in.Giro
	}
	slug = verticalSlug(slug)
	if slug == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "El identificador del giro no es válido."})
		return
	}
	var dup int64
	config.DB.Model(&models.VerticalPlan{}).Where("slug = ? AND id <> ?", slug, p.ID).Count(&dup)
	if dup > 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Ya existe un plan con ese giro."})
		return
	}
	in.PriceMode = "manual" // el precio del plan siempre lo escribe el admin
	if v := strings.TrimSpace(in.PreviewVideoURL); v != "" && models.YouTubeID(v) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "La liga del video no es de YouTube o no se reconoce."})
		return
	}
	if in.ExchangeRate <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "El tipo de cambio debe ser mayor a 0."})
		return
	}
	if in.PriceMXN <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Escribe el precio del plan."})
		return
	}
	for _, v := range []float64{in.SoftwareMXN, in.PriceMXN, in.RailwayUSD, in.BucketGB, in.BucketUSDPerGB,
		in.StoragePriceUSDPerGB, in.OtherCostsMXN, in.MarginPct, in.FeeMXN, in.StripePct, in.StripeFixedMXN, in.StripeIVAPct} {
		if v < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Los montos no pueden ser negativos."})
			return
		}
	}

	// Si cambia el nombre, el producto de Stripe se crea de nuevo con el
	// nombre nuevo (las suscripciones que ya existen no se tocan).
	if p.ID != 0 && p.Name != in.Name {
		p.StripeProductID = ""
	}

	// Se copian campo por campo para no tocar ID, fechas ni el producto de Stripe.
	p.Slug = slug
	p.Giro = in.Giro
	p.Name = in.Name
	p.Description = sanitizePlanHTML(in.Description)
	p.Features = strings.TrimSpace(in.Features)
	p.Badge = strings.TrimSpace(in.Badge)
	p.PreviewVideoURL = strings.TrimSpace(in.PreviewVideoURL)
	p.Active = in.Active
	p.SortOrder = in.SortOrder
	p.PriceMode = in.PriceMode
	p.SoftwareMXN = in.SoftwareMXN
	p.PriceMXN = in.PriceMXN
	p.RoundTo9 = false // el precio automático es exacto
	p.RailwayUSD = in.RailwayUSD
	p.BucketGB = in.BucketGB
	p.BucketUSDPerGB = in.BucketUSDPerGB
	p.StoragePriceUSDPerGB = in.StoragePriceUSDPerGB
	p.OtherCostsMXN = 0 // "Otros costos" ya no se usa
	p.ExchangeRate = in.ExchangeRate
	p.MarginPct = in.MarginPct
	p.FeeMXN = in.FeeMXN
	p.StripePct = in.StripePct
	p.StripeFixedMXN = in.StripeFixedMXN
	p.StripeIVAPct = in.StripeIVAPct

	// Save() escribe también los false/0 (Active, RoundTo9), a diferencia de Updates().
	if err := config.DB.Save(&p).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "No se pudo guardar el plan"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "plan": verticalPlanJSON(p)})
}

// AdminDeleteVerticalPlan — DELETE /admin/api/vertical-plans/:id
func AdminDeleteVerticalPlan(c *gin.Context) {
	res := config.DB.Delete(&models.VerticalPlan{}, c.Param("id"))
	if res.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "No se pudo eliminar el plan"})
		return
	}
	if res.RowsAffected == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "Plan no encontrado"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// formatMXN: 1299 → "1,299"; 489.5 → "489.50".
func formatMXN(v float64) string {
	cents := int64(math.Round(v * 100))
	if cents < 0 {
		cents = 0
	}
	out := groupThousands(cents / 100)
	if frac := cents % 100; frac != 0 {
		out += fmt.Sprintf(".%02d", frac)
	}
	return out
}

// formatMXNCents: siempre con centavos (0.4 → "0.40").
func formatMXNCents(v float64) string {
	cents := int64(math.Round(v * 100))
	if cents < 0 {
		cents = 0
	}
	return fmt.Sprintf("%s.%02d", groupThousands(cents/100), cents%100)
}

func groupThousands(n int64) string {
	whole := strconv.FormatInt(n, 10)
	var b strings.Builder
	for i, ch := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(ch)
	}
	return b.String()
}

// verticalSlug: "Ópticas" → "opticas".
func verticalSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	r := strings.NewReplacer("á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ü", "u", "ñ", "n", " ", "-", "_", "-")
	s = verticalSlugRe.ReplaceAllString(r.Replace(s), "")
	return strings.Trim(s, "-")
}
