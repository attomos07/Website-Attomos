package handlers

// vertical_plans.go — planes por giro (index → "Software para tu giro").
// El precio y los costos se editan desde /admin/plans; el index solo
// muestra los planes activos con el precio ya calculado.

import (
	"fmt"
	"log"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"attomos/config"
	"attomos/models"

	"github.com/gin-gonic/gin"
)

var verticalSlugRe = regexp.MustCompile(`[^a-z0-9-]+`)

// EnsureVerticalPlanSeed crea el plan de ópticas la primera vez.
func EnsureVerticalPlanSeed() {
	var count int64
	if err := config.DB.Model(&models.VerticalPlan{}).Count(&count).Error; err != nil {
		log.Printf("⚠️  Planes por giro: no se pudo contar: %v", err)
		return
	}
	if count > 0 {
		return
	}
	p := models.DefaultOpticaPlan()
	if err := config.DB.Create(&p).Error; err != nil {
		log.Printf("⚠️  Planes por giro: no se pudo crear el plan de ópticas: %v", err)
		return
	}
	log.Println("✅ Planes por giro: plan de ópticas creado")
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
			"slug":            p.Slug,
			"giro":            p.Giro,
			"name":            p.Name,
			"description":     p.Description,
			"features":        p.FeatureList(),
			"badge":           p.Badge,
			"previewImageUrl": p.PreviewImageURL,
			"price":           calc.PriceMXN,
			"priceLabel":      formatMXN(calc.PriceMXN), // "1,299" o "489.50"
		})
	}
	return out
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
	if in.PriceMode != "manual" {
		in.PriceMode = "auto"
	}
	if in.ExchangeRate <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "El tipo de cambio debe ser mayor a 0."})
		return
	}
	if in.PriceMode == "manual" && in.PriceMXN <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Escribe el precio manual."})
		return
	}
	for _, v := range []float64{in.SoftwareMXN, in.PriceMXN, in.RailwayUSD, in.BucketGB, in.BucketUSDPerGB,
		in.OtherCostsMXN, in.MarginPct, in.FeeMXN, in.StripePct, in.StripeFixedMXN, in.StripeIVAPct, in.CFDIMXN} {
		if v < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Los montos no pueden ser negativos."})
			return
		}
	}

	// Se copian campo por campo para no tocar ID ni fechas.
	p.Slug = slug
	p.Giro = in.Giro
	p.Name = in.Name
	p.Description = strings.TrimSpace(in.Description)
	p.Features = strings.TrimSpace(in.Features)
	p.Badge = strings.TrimSpace(in.Badge)
	p.PreviewImageURL = strings.TrimSpace(in.PreviewImageURL)
	p.Active = in.Active
	p.SortOrder = in.SortOrder
	p.PriceMode = in.PriceMode
	p.SoftwareMXN = in.SoftwareMXN
	p.PriceMXN = in.PriceMXN
	p.RoundTo9 = in.RoundTo9
	p.RailwayUSD = in.RailwayUSD
	p.BucketGB = in.BucketGB
	p.BucketUSDPerGB = in.BucketUSDPerGB
	p.OtherCostsMXN = in.OtherCostsMXN
	p.ExchangeRate = in.ExchangeRate
	p.MarginPct = in.MarginPct
	p.FeeMXN = in.FeeMXN
	p.StripePct = in.StripePct
	p.StripeFixedMXN = in.StripeFixedMXN
	p.StripeIVAPct = in.StripeIVAPct
	p.CFDIMXN = in.CFDIMXN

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
	whole := strconv.FormatInt(cents/100, 10)
	var b strings.Builder
	for i, ch := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(ch)
	}
	if frac := cents % 100; frac != 0 {
		b.WriteString(fmt.Sprintf(".%02d", frac))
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
