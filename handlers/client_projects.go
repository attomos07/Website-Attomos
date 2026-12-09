package handlers

// client_projects.go — white label: un proyecto de Railway por cliente.
//
// Flujo:
//  1. El cliente paga un plan por giro ("v-optica") → se crea su
//     ClientProject en "pending" (EnsureClientProject, desde la activación).
//  2. El admin crea el proyecto en Railway a mano y lo vincula en
//     /admin/projects pegando la liga del proyecto → queda "active".
//  3. Cada mes Stripe crea la factura de renovación (invoice.created) y aquí
//     se consulta lo que consumió su proyecto en Railway: si pasó de lo
//     incluido en el plan se agrega "Hosting adicional", y siempre el
//     almacenamiento por GB. Stripe cobra todo junto.
//  4. El cliente ve su sistema, su dominio y su consumo en /mi-sistema.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"strings"
	"time"

	"attomos/config"
	"attomos/models"
	"attomos/railwayapi"

	"github.com/gin-gonic/gin"
	stripe "github.com/stripe/stripe-go/v78"
	"github.com/stripe/stripe-go/v78/invoiceitem"
)

// Cada cuánto se vuelve a leer el consumo cuando el cliente abre su panel.
const clientProjectSyncEvery = 6 * time.Hour

// ── Alta y estado ───────────────────────────────────────────────────────────

// EnsureClientProject crea (o reactiva) el proyecto del cliente al pagar un
// plan por giro. Queda "pending" hasta que el admin vincule su proyecto.
func EnsureClientProject(userID uint, planID string) {
	var p models.ClientProject
	err := config.DB.Where("user_id = ?", userID).First(&p).Error
	if err != nil {
		p = models.ClientProject{UserID: userID, PlanID: planID, Status: models.ClientProjectPending}
		if err := config.DB.Create(&p).Error; err != nil {
			log.Printf("⚠️  [PROYECTOS] No se pudo crear el proyecto del usuario %d: %v", userID, err)
			return
		}
		log.Printf("🆕 [PROYECTOS] Usuario %d pagó %s — falta vincular su proyecto de Railway", userID, planID)
		return
	}
	p.PlanID = planID
	if p.Status == models.ClientProjectCancelled {
		if p.RailwayProjectID != "" {
			p.Status = models.ClientProjectActive
		} else {
			p.Status = models.ClientProjectPending
		}
	}
	config.DB.Save(&p)
}

// markClientProjectCancelled — al cancelarse la suscripción.
func markClientProjectCancelled(userID uint) {
	config.DB.Model(&models.ClientProject{}).Where("user_id = ?", userID).
		Update("status", models.ClientProjectCancelled)
}

// IsSoftwareOnlyUser — true si el cliente solo paga el software (plan por
// giro). Su panel en Attomos es solo "Mi sistema".
func IsSoftwareOnlyUser(userID uint) bool {
	var sub models.Subscription
	if err := config.DB.Select("plan").Where("user_id = ?", userID).First(&sub).Error; err != nil {
		return false
	}
	return IsVerticalPlanID(sub.Plan)
}

// verticalPlanForBilling busca el plan aunque esté oculto del index: los
// clientes que ya lo pagan se siguen cobrando con sus números.
func verticalPlanForBilling(planID string) (*models.VerticalPlan, error) {
	slug := strings.TrimPrefix(planID, VerticalPlanPrefix)
	if slug == "" {
		return nil, errors.New("plan vacío")
	}
	var p models.VerticalPlan
	if err := config.DB.Where("slug = ?", slug).First(&p).Error; err != nil {
		return nil, fmt.Errorf("plan %q no encontrado", slug)
	}
	return &p, nil
}

// ── Consumo ─────────────────────────────────────────────────────────────────

// usagePeriodStart — desde cuándo se cuenta el consumo del mes en curso:
// el inicio del periodo de su suscripción, o el día 1 si no hay.
func usagePeriodStart(userID uint) time.Time {
	var sub models.Subscription
	if err := config.DB.Where("user_id = ?", userID).First(&sub).Error; err == nil && sub.CurrentPeriodStart != nil {
		return *sub.CurrentPeriodStart
	}
	now := time.Now()
	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
}

// syncClientProject lee de Railway el consumo del periodo actual y el
// tamaño del bucket, y lo guarda en el proyecto.
func syncClientProject(ctx context.Context, p *models.ClientProject) error {
	if p.RailwayProjectID == "" {
		return errors.New("el proyecto no está vinculado")
	}
	usage, err := railwayapi.GetProjectUsage(ctx, p.RailwayProjectID, usagePeriodStart(p.UserID), time.Now())
	if err != nil {
		return err
	}
	gb, err := railwayapi.GetBucketGB(ctx, p.BucketID, p.RailwayEnvironmentID)
	if err != nil {
		log.Printf("⚠️  [PROYECTOS] Bucket de %s: %v", p.RailwayProjectID, err)
		gb = p.LastBucketGB
	}
	now := time.Now()
	p.LastRailwayUSD = usage.CostUSD
	p.LastBucketGB = gb
	p.LastSyncedAt = &now
	return config.DB.Model(p).Updates(map[string]any{
		"last_railway_usd": p.LastRailwayUSD,
		"last_bucket_gb":   p.LastBucketGB,
		"last_synced_at":   p.LastSyncedAt,
	}).Error
}

// projectView — lo que ven el admin y el cliente de un proyecto.
func projectView(p models.ClientProject, plan *models.VerticalPlan) gin.H {
	out := gin.H{
		"id":                   p.ID,
		"userId":               p.UserID,
		"planId":               p.PlanID,
		"status":               p.Status,
		"railwayProjectId":     p.RailwayProjectID,
		"railwayProjectName":   p.RailwayProjectName,
		"railwayDomain":        p.RailwayDomain,
		"customDomain":         p.CustomDomain,
		"siteUrl":              p.SiteURL(),
		"notes":                p.Notes,
		"hasBucket":            p.BucketID != "",
		"lastRailwayUsd":       p.LastRailwayUSD,
		"lastBucketGb":         p.LastBucketGB,
		"lastSyncedAt":         p.LastSyncedAt,
		"createdAt":            p.CreatedAt,
		"railwayProjectUrl":    "",
		"estimatedExtrasMxn":   0.0,
		"estimatedExcessMxn":   0.0,
		"estimatedStorageMxn":  0.0,
		"includedRailwayUsd":   0.0,
		"planName":             p.PlanID,
		"planPriceMxn":         0.0,
		"storagePriceMxnPerGb": 0.0,
	}
	if p.RailwayProjectID != "" {
		out["railwayProjectUrl"] = "https://railway.com/project/" + p.RailwayProjectID
	}
	if plan != nil {
		e := plan.UsageExtras(p.LastRailwayUSD, p.LastBucketGB)
		out["estimatedExtrasMxn"] = e.TotalMXN
		out["estimatedExcessMxn"] = e.ExcessMXN
		out["estimatedStorageMxn"] = e.StorageMXN
		out["includedRailwayUsd"] = e.IncludedUSD
		out["planName"] = plan.Name
		out["planPriceMxn"] = plan.Calc().PriceMXN
		out["storagePriceMxnPerGb"] = plan.StoragePriceMXNPerGB()
	}
	return out
}

// ── Cobro mensual (webhook invoice.created) ─────────────────────────────────

// handleInvoiceCreatedUsage agrega a la factura de renovación lo que el
// cliente consumió de más en Railway y su almacenamiento. Stripe deja la
// factura en borrador ~1 hora antes de cobrarla: en ese rato se le pueden
// agregar conceptos. Solo aplica a renovaciones (subscription_cycle).
func handleInvoiceCreatedUsage(inv *stripe.Invoice) {
	if inv == nil || inv.BillingReason != stripe.InvoiceBillingReasonSubscriptionCycle || inv.Status != stripe.InvoiceStatusDraft {
		return
	}
	if inv.Subscription == nil || inv.Subscription.ID == "" || inv.Customer == nil {
		return
	}

	var sub models.Subscription
	if err := config.DB.Where("stripe_subscription_id = ?", inv.Subscription.ID).First(&sub).Error; err != nil {
		return
	}
	if !IsVerticalPlanID(sub.Plan) {
		return // solo los planes por giro llevan consumo
	}
	var project models.ClientProject
	if err := config.DB.Where("user_id = ?", sub.UserID).First(&project).Error; err != nil || project.RailwayProjectID == "" {
		log.Printf("ℹ️  [CONSUMO] Factura %s: el usuario %d no tiene proyecto vinculado, sin cargos extra", inv.ID, sub.UserID)
		return
	}
	plan, err := verticalPlanForBilling(sub.Plan)
	if err != nil {
		log.Printf("⚠️  [CONSUMO] Factura %s: %v", inv.ID, err)
		return
	}

	start := time.Unix(inv.PeriodStart, 0)
	end := time.Unix(inv.PeriodEnd, 0)
	if !end.After(start) { // por si Stripe no trae el periodo
		end = time.Unix(inv.Created, 0)
		start = end.AddDate(0, -1, 0)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	usage, err := railwayapi.GetProjectUsage(ctx, project.RailwayProjectID, start, end)
	if err != nil {
		log.Printf("❌ [CONSUMO] Factura %s: no se pudo leer el consumo de Railway: %v", inv.ID, err)
		return
	}
	bucketGB, err := railwayapi.GetBucketGB(ctx, project.BucketID, project.RailwayEnvironmentID)
	if err != nil {
		log.Printf("⚠️  [CONSUMO] Factura %s: bucket: %v (se usa la última lectura)", inv.ID, err)
		bucketGB = project.LastBucketGB
	}

	extras := plan.UsageExtras(usage.CostUSD, bucketGB)
	charge := models.ProjectUsageCharge{
		ClientProjectID: project.ID,
		UserID:          sub.UserID,
		StripeInvoiceID: inv.ID,
		PeriodStart:     start,
		PeriodEnd:       end,
		RailwayUSD:      math.Round(usage.CostUSD*10000) / 10000,
		IncludedUSD:     extras.IncludedUSD,
		ExcessUSD:       math.Round(extras.ExcessUSD*10000) / 10000,
		ExcessMXN:       extras.ExcessMXN,
		BucketGB:        math.Round(bucketGB*1000) / 1000,
		StorageMXN:      extras.StorageMXN,
		TotalMXN:        extras.TotalMXN,
	}
	// El registro va primero: si el webhook llega dos veces, el segundo choca
	// con el StripeInvoiceID único y no se cobra doble.
	if err := config.DB.Create(&charge).Error; err != nil {
		log.Printf("ℹ️  [CONSUMO] Factura %s ya procesada", inv.ID)
		return
	}

	stripe.Key = os.Getenv("STRIPE_SECRET_KEY")
	currency := string(inv.Currency)
	if currency == "" {
		currency = "mxn"
	}
	addItem := func(amountMXN float64, desc string) error {
		cents := int64(math.Round(amountMXN * 100))
		if cents <= 0 {
			return nil
		}
		params := &stripe.InvoiceItemParams{
			Customer:    stripe.String(inv.Customer.ID),
			Invoice:     stripe.String(inv.ID),
			Amount:      stripe.Int64(cents),
			Currency:    stripe.String(currency),
			Description: stripe.String(desc),
		}
		params.AddMetadata("client_project_id", fmt.Sprint(project.ID))
		_, err := invoiceitem.New(params)
		return err
	}

	var failed error
	if err := addItem(extras.ExcessMXN, fmt.Sprintf("Hosting adicional: consumo de $%.2f USD (incluye $%.2f USD)", usage.CostUSD, extras.IncludedUSD)); err != nil {
		failed = err
	}
	if failed == nil {
		if err := addItem(extras.StorageMXN, fmt.Sprintf("Almacenamiento: %.2f GB", bucketGB)); err != nil {
			failed = err
		}
	}
	if failed != nil {
		log.Printf("❌ [CONSUMO] Factura %s: Stripe no aceptó el cargo: %v", inv.ID, failed)
		config.DB.Delete(&charge)
		return
	}

	// Ya cerró el periodo: la lectura del panel arranca de cero.
	config.DB.Model(&project).Updates(map[string]any{"last_railway_usd": 0, "last_bucket_gb": bucketGB})
	log.Printf("✅ [CONSUMO] Factura %s: Railway $%.2f USD → extra $%.2f MXN (hosting $%.2f + almacenamiento $%.2f)",
		inv.ID, usage.CostUSD, extras.TotalMXN, extras.ExcessMXN, extras.StorageMXN)
}

// ── Admin ───────────────────────────────────────────────────────────────────

// AdminProjectsPage — GET /admin/projects
func AdminProjectsPage(c *gin.Context) {
	c.HTML(http.StatusOK, "admin-projects", nil)
}

// AdminListClientProjects — GET /admin/api/client-projects
func AdminListClientProjects(c *gin.Context) {
	var projects []models.ClientProject
	if err := config.DB.Order("FIELD(status, 'pending', 'active', 'cancelled'), updated_at desc").Find(&projects).Error; err != nil {
		// FIELD() es de MySQL; si la base no lo soporta, orden simple.
		config.DB.Order("updated_at desc").Find(&projects)
	}

	userIDs := make([]uint, 0, len(projects))
	for _, p := range projects {
		userIDs = append(userIDs, p.UserID)
	}
	users := map[uint]models.User{}
	subs := map[uint]models.Subscription{}
	if len(userIDs) > 0 {
		var ul []models.User
		config.DB.Where("id IN ?", userIDs).Find(&ul)
		for _, u := range ul {
			users[u.ID] = u
		}
		var sl []models.Subscription
		config.DB.Where("user_id IN ?", userIDs).Find(&sl)
		for _, s := range sl {
			subs[s.UserID] = s
		}
	}
	plans := map[string]*models.VerticalPlan{}

	out := make([]gin.H, 0, len(projects))
	for _, p := range projects {
		plan, ok := plans[p.PlanID]
		if !ok {
			plan, _ = verticalPlanForBilling(p.PlanID)
			plans[p.PlanID] = plan
		}
		row := projectView(p, plan)
		u := users[p.UserID]
		row["company"] = u.Company
		row["email"] = u.Email
		if s, ok := subs[p.UserID]; ok {
			row["subscriptionStatus"] = s.Status
			row["nextChargeAt"] = s.CurrentPeriodEnd
		}
		out = append(out, row)
	}
	c.JSON(http.StatusOK, gin.H{
		"success":          true,
		"projects":         out,
		"railwayConnected": railwayapi.Configured(),
	})
}

// AdminCreateClientProject — POST /admin/api/client-projects
// Para clientes que ya pagaban antes de esta función: se busca por correo.
func AdminCreateClientProject(c *gin.Context) {
	var in struct {
		Email string `json:"email"`
	}
	if err := c.ShouldBindJSON(&in); err != nil || strings.TrimSpace(in.Email) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Escribe el correo del cliente."})
		return
	}
	var user models.User
	if err := config.DB.Where("email = ?", strings.TrimSpace(strings.ToLower(in.Email))).First(&user).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "No hay ningún cliente con ese correo."})
		return
	}
	var sub models.Subscription
	config.DB.Where("user_id = ?", user.ID).First(&sub)
	if !IsVerticalPlanID(sub.Plan) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Ese cliente no tiene un plan por giro (solo software)."})
		return
	}
	EnsureClientProject(user.ID, sub.Plan)
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// AdminLinkClientProject — POST /admin/api/client-projects/:id/link
// Recibe la liga (o el ID) del proyecto de Railway y trae de ahí su nombre,
// dominio y bucket.
func AdminLinkClientProject(c *gin.Context) {
	var p models.ClientProject
	if err := config.DB.First(&p, c.Param("id")).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Proyecto no encontrado"})
		return
	}
	var in struct {
		Project string `json:"project"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Datos inválidos"})
		return
	}
	projectID := railwayapi.ParseProjectID(in.Project)
	if projectID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Pega la liga del proyecto como sale en Railway (railway.com/project/…) o su ID."})
		return
	}
	var dup int64
	config.DB.Model(&models.ClientProject{}).Where("railway_project_id = ? AND id <> ?", projectID, p.ID).Count(&dup)
	if dup > 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Ese proyecto de Railway ya está vinculado a otro cliente."})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	info, err := railwayapi.GetProjectInfo(ctx, projectID)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": railwayErrorText(err)})
		return
	}

	p.RailwayProjectID = info.ID
	p.RailwayProjectName = info.Name
	p.RailwayEnvironmentID = info.EnvironmentID
	p.RailwayDomain = info.Domain
	if info.CustomDomain != "" {
		p.CustomDomain = info.CustomDomain
	}
	p.BucketID = info.BucketID
	if p.Status != models.ClientProjectCancelled {
		p.Status = models.ClientProjectActive
	}
	if err := config.DB.Save(&p).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "No se pudo guardar"})
		return
	}
	if err := syncClientProject(ctx, &p); err != nil {
		log.Printf("⚠️  [PROYECTOS] Vinculado pero sin consumo: %v", err)
	}
	plan, _ := verticalPlanForBilling(p.PlanID)
	c.JSON(http.StatusOK, gin.H{"success": true, "project": projectView(p, plan)})
}

// AdminUpdateClientProject — PUT /admin/api/client-projects/:id
func AdminUpdateClientProject(c *gin.Context) {
	var p models.ClientProject
	if err := config.DB.First(&p, c.Param("id")).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Proyecto no encontrado"})
		return
	}
	var in struct {
		CustomDomain string `json:"customDomain"`
		Notes        string `json:"notes"`
		Status       string `json:"status"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Datos inválidos"})
		return
	}
	domain := strings.ToLower(strings.TrimSpace(in.CustomDomain))
	domain = strings.TrimPrefix(strings.TrimPrefix(domain, "https://"), "http://")
	domain = strings.TrimSuffix(domain, "/")
	if domain != "" && (strings.ContainsAny(domain, " /") || !strings.Contains(domain, ".")) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "El dominio no es válido (ej. opticaclara.com)."})
		return
	}
	switch in.Status {
	case models.ClientProjectPending, models.ClientProjectActive, models.ClientProjectCancelled:
		p.Status = in.Status
	}
	if p.Status == models.ClientProjectActive && p.RailwayProjectID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Primero vincula el proyecto de Railway."})
		return
	}
	p.CustomDomain = domain
	p.Notes = strings.TrimSpace(in.Notes)
	if err := config.DB.Save(&p).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "No se pudo guardar"})
		return
	}
	plan, _ := verticalPlanForBilling(p.PlanID)
	c.JSON(http.StatusOK, gin.H{"success": true, "project": projectView(p, plan)})
}

// AdminSyncClientProject — POST /admin/api/client-projects/:id/sync
func AdminSyncClientProject(c *gin.Context) {
	var p models.ClientProject
	if err := config.DB.First(&p, c.Param("id")).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Proyecto no encontrado"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	if err := syncClientProject(ctx, &p); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": railwayErrorText(err)})
		return
	}
	plan, _ := verticalPlanForBilling(p.PlanID)
	c.JSON(http.StatusOK, gin.H{"success": true, "project": projectView(p, plan)})
}

// AdminClientProjectCharges — GET /admin/api/client-projects/:id/charges
func AdminClientProjectCharges(c *gin.Context) {
	var charges []models.ProjectUsageCharge
	config.DB.Where("client_project_id = ?", c.Param("id")).Order("period_end desc").Limit(24).Find(&charges)
	c.JSON(http.StatusOK, gin.H{"success": true, "charges": charges})
}

func railwayErrorText(err error) string {
	if errors.Is(err, railwayapi.ErrNoToken) {
		return "Falta conectar Railway: agrega la variable RAILWAY_API_TOKEN (token de cuenta o de workspace)."
	}
	msg := err.Error()
	if strings.Contains(strings.ToLower(msg), "not authorized") || strings.Contains(msg, "HTTP 401") || strings.Contains(msg, "HTTP 403") {
		return "Railway no dejó leer ese proyecto: revisa que el token sea de la cuenta o del workspace donde está."
	}
	if strings.Contains(strings.ToLower(msg), "not found") || strings.Contains(msg, "no encontrado") {
		return "Railway no encontró ese proyecto. Revisa la liga."
	}
	return "No se pudo consultar Railway: " + msg
}

// ── Cliente: Mi sistema ─────────────────────────────────────────────────────

// MiSistemaPage — GET /mi-sistema
func MiSistemaPage(c *gin.Context) {
	c.HTML(http.StatusOK, "mi-sistema.html", nil)
}

// GetMiSistema — GET /api/mi-sistema
// Su sistema, su dominio, su plan y lo que va de consumo este mes.
func GetMiSistema(c *gin.Context) {
	userInterface, ok := c.Get("user")
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "No autenticado"})
		return
	}
	user := userInterface.(*models.User)

	var sub models.Subscription
	if err := config.DB.Where("user_id = ?", user.ID).First(&sub).Error; err != nil || !IsVerticalPlanID(sub.Plan) {
		c.JSON(http.StatusOK, gin.H{"success": true, "softwareOnly": false})
		return
	}
	plan, _ := verticalPlanForBilling(sub.Plan)

	var project models.ClientProject
	if err := config.DB.Where("user_id = ?", user.ID).First(&project).Error; err != nil {
		// Pagó antes de que existiera este registro.
		EnsureClientProject(user.ID, sub.Plan)
		config.DB.Where("user_id = ?", user.ID).First(&project)
	}

	// Consumo al día (cada 6 horas como máximo, para no pegarle a Railway en cada visita).
	if project.Status == models.ClientProjectActive && railwayapi.Configured() &&
		(project.LastSyncedAt == nil || time.Since(*project.LastSyncedAt) > clientProjectSyncEvery) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
		if err := syncClientProject(ctx, &project); err != nil {
			log.Printf("⚠️  [MI SISTEMA] Usuario %d: %v", user.ID, err)
		}
		cancel()
	}

	var charges []models.ProjectUsageCharge
	config.DB.Where("user_id = ?", user.ID).Order("period_end desc").Limit(12).Find(&charges)

	view := projectView(project, plan)
	// El cliente no necesita los IDs internos de Railway.
	delete(view, "railwayProjectId")
	delete(view, "railwayProjectUrl")
	delete(view, "notes")

	c.JSON(http.StatusOK, gin.H{
		"success":      true,
		"softwareOnly": true,
		"company":      user.Company,
		"project":      view,
		"subscription": gin.H{
			"status":       sub.Status,
			"nextChargeAt": sub.CurrentPeriodEnd,
		},
		"charges": charges,
	})
}
