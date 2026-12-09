package main

import (
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"attomos/config"
	"attomos/handlers"
	"attomos/middleware"
	"attomos/models"
	"attomos/storage"

	"attomos/auth"
	"attomos/handlers/admin"
	"attomos/handlers/foundation"
	"attomos/realtime"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
)

// getTemplateFiles recorre recursivamente la carpeta dada y devuelve todos los .html,
// sin importar en qué subcarpeta (client/, admin/, auth/, ...) estén.
func getTemplateFiles(root string) []string {
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(path, ".html") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		log.Printf("Error buscando templates en %s: %v", root, err)
	}
	return files
}

func main() {
	// Cargar variables de entorno
	if err := godotenv.Load(); err != nil {
		log.Println("⚠️  Advertencia: No se encontró archivo .env")
	}

	// Conectar a la base de datos
	config.ConnectDatabase()

	// Migrar modelos
	if err := config.DB.AutoMigrate(
		&models.User{},
		&models.Agent{},
		&models.Subscription{},
		&models.Payment{},
		&models.GoogleCloudProject{},
		&models.GlobalServer{},           // ← Servidor compartido global para AtomicBots
		&models.Appointment{},            // ← Citas (manual + Google Sheets + agente)
		&models.MyBusinessInfo{},         // ← Perfil de negocio del usuario
		&models.Invoice{},                // ← Solicitudes de factura
		&models.PaymentConfig{},          // ← Config de pagos del bot (CLABE + Stripe Connect)
		&models.Order{},                  // ← Pedidos (giros de comida: pizzería, mariscos, etc.)
		&models.OrderStatusLog{},         // ← Historial de estatus de los pedidos (Laboratorio)
		&models.MyAgencyInfo{},           // ← Perfil de dependencia gubernamental
		&models.AgencyInscription{},      // ← Inscripciones ciudadanas a cursos
		&models.ClickPaymeTransaction{},  // ← Transacciones Click/Payme (Uzbekistán, Telegram)
		&models.PasswordReset{},          // ← Códigos/tokens de recuperación de contraseña
		&handlers.Flow{},                 // ← Flujos de automatización (gubernamental)
		&handlers.FlowOption{},           // ← Opciones de respuesta de cada flujo
		&models.FoundationUser{},         // ← Foundation: donadores y rescatistas
		&models.FoundationRescuer{},      // ← Foundation: perfil público de la rescatista
		&models.FoundationPlan{},         // ← Foundation: planes de suscripción mensual
		&models.FoundationPayoutMethod{}, // ← Foundation: datos para transferencias directas
		&models.FoundationPledge{},       // ← Foundation: aportes (suscripción mensual o única)
		&models.FoundationPayment{},      // ← Foundation: cada cobro exitoso
		&models.FoundationFile{},         // ← Foundation: foto de perfil en el Drive de la rescatista
		&models.TelegramConnect{},        // ← "Conectar Telegram" (bots creados por el bot administrador)
		&models.VerticalPlan{},           // ← Planes por giro del index (precio y costos desde /admin/plans)
		&models.ClientProject{},          // ← White label: proyecto de Railway de cada cliente (/admin/projects)
		&models.ProjectUsageCharge{},     // ← White label: consumo cobrado en cada factura
	); err != nil {
		log.Fatal("❌ Error en migración:", err)
	}

	// Inventario (sidebar → Inventario): artículos, departamentos, ajustes,
	// kárdex, fotos y — solo ópticas — colores, materiales y tipos de armazón.
	if err := config.DB.AutoMigrate(models.InventoryModels()...); err != nil {
		log.Fatal("❌ Error en migración del inventario:", err)
	}
	// Punto de venta (sidebar → Punto de venta): clientes, ventas, créditos,
	// abonos, plantilla del ticket y corte de caja.
	if err := config.DB.AutoMigrate(models.PosModels()...); err != nil {
		log.Fatal("❌ Error en migración del punto de venta:", err)
	}
	// Optometría (sidebar → Optometría, ópticas): plantillas, exámenes,
	// órdenes de laboratorio, garantías y antecedentes.
	if err := config.DB.AutoMigrate(models.OptometriaModels()...); err != nil {
		log.Fatal("❌ Error en migración de optometría:", err)
	}
	// Usuarios del equipo (ópticas): cuentas con contraseña y roles.
	if err := config.DB.AutoMigrate(models.StaffModels()...); err != nil {
		log.Fatal("❌ Error en migración de usuarios del equipo:", err)
	}
	// Bitácora del equipo (quién hizo qué).
	if err := config.DB.AutoMigrate(models.ActivityModels()...); err != nil {
		log.Fatal("❌ Error en migración de la bitácora:", err)
	}
	handlers.StartActivityJanitor()
	// Página pública del negocio (/n/:slug) y cuentas de sus clientes.
	if err := config.DB.AutoMigrate(models.CustomerModels()...); err != nil {
		log.Fatal("❌ Error en migración de clientes del negocio:", err)
	}

	log.Println("✅ Base de datos conectada y migrada")
	// Blog (attomos.com/blog): artículos que se escriben desde
	// /admin/blog. La primera vez se cargan los artículos que antes eran fijos.
	if err := config.DB.AutoMigrate(&models.BlogCategory{}, &models.BlogTag{}, &models.BlogPost{}); err != nil {
		log.Fatal("❌ Error en migración del blog:", err)
	}
	handlers.EnsureBlogSeed()
	handlers.EnsureVerticalPlanSeed()             // plan de ópticas la primera vez
	handlers.MigrateLegacySoftwareSubscriptions() // software y agente van en suscripciones separadas

	handlers.InitTelegramManager()
	handlers.StartBotShopSweeper() // tienda del bot: confirma pagos con tarjeta y libera apartados vencidos

	// ============================================
	// INICIALIZAR GOOGLE OAUTH
	// ============================================
	if err := auth.InitGoogleOAuth(); err != nil {
		log.Printf("⚠️  Google OAuth no inicializado: %v", err)
		log.Println("ℹ️  El login/registro con Google no estará disponible")
	} else {
		log.Println("✅ Google OAuth inicializado correctamente")
	}

	// ============================================
	// INICIALIZAR GOOGLE INTEGRATION (Calendar & Sheets)
	// ============================================
	googleIntegrationHandler, err := handlers.NewGoogleIntegrationHandler()
	if err != nil {
		log.Printf("⚠️  Google Integration no inicializado: %v", err)
		log.Println("ℹ️  La integración de Calendar y Sheets no estará disponible")
	} else {
		log.Println("✅ Google Integration inicializado correctamente")
	}

	// ============================================
	// INICIALIZAR META WHATSAPP HANDLER
	// ============================================
	metaWhatsAppHandler, err := handlers.NewMetaWhatsAppHandler()
	if err != nil {
		log.Printf("⚠️  Meta WhatsApp no inicializado: %v", err)
		log.Println("ℹ️  La integración de WhatsApp Business no estará disponible")
		log.Println("💡 Verifica que tengas configuradas las variables:")
		log.Println("   - META_APP_ID")
		log.Println("   - META_APP_SECRET")
		log.Println("   - META_REDIRECT_URL")
	} else {
		log.Println("✅ Meta WhatsApp Handler inicializado correctamente")
	}

	// Configurar Gin
	if os.Getenv("ENVIRONMENT") == "production" {
		gin.SetMode(gin.ReleaseMode)
	}

	router := gin.Default()

	// CORS
	allowedOrigins := []string{"http://localhost:3000", "http://localhost:8080"}

	// Agregar FRONTEND_URL si existe
	if frontendURL := os.Getenv("FRONTEND_URL"); frontendURL != "" {
		allowedOrigins = append(allowedOrigins, frontendURL)
	}

	router.Use(cors.New(cors.Config{
		AllowOrigins:     allowedOrigins,
		AllowMethods:     []string{"GET", "POST", "PUT", "DELETE", "OPTIONS", "PATCH"},
		AllowHeaders:     []string{"Origin", "Content-Type", "Authorization"},
		ExposeHeaders:    []string{"Content-Length"},
		AllowCredentials: true,
	}))

	// Servir archivos estáticos
	router.Static("/static", "./static")

	// Cargar todos los templates (recursivo)
	router.LoadHTMLFiles(getTemplateFiles("templates")...)

	// ============================================
	// RUTAS PÚBLICAS
	// ============================================

	// Landing page con precios de Stripe
	router.GET("/", handlers.GetIndexPage)

	// Autenticación tradicional
	router.POST("/api/register", handlers.Register)
	router.POST("/api/login", handlers.Login)
	router.POST("/api/logout", handlers.Logout)

	// Plans Data API - Obtener datos de planes dinámicamente (PÚBLICO)
	router.GET("/api/plans-data", handlers.GetPlansDataAPI)
	router.GET("/api/vertical-plans/:slug", handlers.GetVerticalPlanPublic) // plan por giro para el checkout ("v-optica")

	// ============================================
	// GOOGLE OAUTH ROUTES
	// ============================================
	router.GET("/api/auth/google/login", auth.GoogleLogin)
	router.GET("/api/auth/google/callback", auth.GoogleCallback)

	// ============================================
	// 💳 STRIPE WEBHOOK (PÚBLICO — sin auth)
	// ============================================
	router.POST("/webhook/stripe", handlers.StripeWebhookHandler)
	log.Println("✅ Stripe Webhook configurado en: /webhook/stripe")

	router.POST("/webhook/click/:branch_id", handlers.ClickWebhookHandler)
	router.POST("/webhook/payme/:branch_id", handlers.PaymeWebhookHandler)
	log.Println("✅ Click/Payme Webhooks configurados en: /webhook/click/:branch_id y /webhook/payme/:branch_id")

	// ============================================
	// 🔧 WEBHOOK PROXY - Meta WhatsApp (PÚBLICO)
	// ============================================
	// IMPORTANTE: Estas rutas DEBEN ser públicas porque Meta las llama directamente
	router.GET("/webhook/meta/:agent_id", handlers.WebhookProxy)
	router.POST("/webhook/meta/:agent_id", handlers.WebhookProxy)
	log.Println("✅ Webhook Proxy configurado en: /webhook/meta/:agent_id")

	// ============================================
	// 🌐 WEBHOOK APP DE META - Attomos Tech Provider (PÚBLICO)
	// ============================================
	// Webhook único a nivel app (el que se configura en developers.facebook.com).
	// Recibe eventos de todas las WABA conectadas a la app de Attomos.
	router.GET("/webhook/meta-app", handlers.VerifyMetaAppWebhook)
	router.POST("/webhook/meta-app", handlers.ReceiveMetaAppWebhook)
	log.Println("✅ Webhook de la app de Meta configurado en: /webhook/meta-app")

	// ============================================
	// 🎓 ATTOMOS ACADEMY — Cursos de idiomas (público)
	// ============================================
	router.GET("/academy", func(c *gin.Context) {
		c.HTML(200, "academy.html", nil)
	})
	router.GET("/academy/:course", func(c *gin.Context) {
		c.HTML(200, "academy.html", nil)
	})
	log.Println("✅ Attomos Academy configurado en: /academy")

	// ============================================
	// 💰 ATTOMOS FINANCE — Rendimientos SOFIPOs, bancos y CETES (público)
	// ============================================
	router.GET("/finance", func(c *gin.Context) {
		c.HTML(200, "finance.html", nil)
	})
	log.Println("✅ Attomos Finance configurado en: /finance")

	// ============================================
	// 🐾 ATTOMOS FOUNDATION — Donaciones a rescatistas independientes
	// Páginas, API (/api/foundation), webhook de Stripe Connect y fotos en Drive
	// ============================================
	foundation.RegisterFoundationRoutes(router)

	// ============================================
	// RUTAS PROTEGIDAS (API)
	// ============================================

	protected := router.Group("/api")
	protected.Use(middleware.AuthRequired())
	{
		// Usuario
		protected.GET("/me", handlers.GetCurrentUser)
		protected.GET("/mi-sistema", handlers.GetMiSistema) // white label: sistema, dominio y consumo
		// Tiempo real del panel (Recepción, Optometría, Laboratorio, Inventario)
		protected.GET("/live", handlers.LiveStream)
		// Usuarios del equipo (solo el dueño)
		// Bitácora del equipo (solo el dueño)
		protected.GET("/bitacora", handlers.BitacoraList)
		protected.GET("/bitacora/personas", handlers.BitacoraPeople)
		equipo := protected.Group("/equipo", handlers.ActivityTracker("equipo"))
		{
			equipo.GET("", handlers.StaffList)
			equipo.POST("", handlers.StaffCreate)
			equipo.PUT("/:id", handlers.StaffUpdate)
			equipo.DELETE("/:id", handlers.StaffDelete)
		}
		protected.GET("/project-status", handlers.GetProjectStatus)
		protected.PUT("/user/password", handlers.UpdatePassword)
		protected.PUT("/user/email", handlers.UpdateEmail)
		protected.DELETE("/user/account", handlers.DeleteAccount)

		// Agentes
		protected.POST("/agents", handlers.CreateAgent)
		protected.GET("/agents", handlers.GetAgents)
		// "Conectar Telegram" con un toque (onboarding).
		protected.POST("/telegram/connect", handlers.TelegramConnectStart)
		protected.GET("/telegram/connect/:code", handlers.TelegramConnectStatus)
		protected.GET("/agents/:id", handlers.GetAgent)
		protected.GET("/agents/:id/qr", handlers.GetAgentQRCode)
		protected.GET("/agents/:id/logs", handlers.GetAgentLogs)
		protected.GET("/agents/:id/logs/stream", handlers.StreamAgentLogs)
		protected.PUT("/agents/:id", handlers.UpdateAgent)
		protected.PUT("/agents/:id/response-mode", handlers.SetAgentResponseMode)
		protected.DELETE("/agents/:id", handlers.DeleteAgent)
		protected.PATCH("/agents/:id/toggle", handlers.ToggleAgentStatus)
		protected.POST("/agents/:id/redeploy", handlers.RedeployAgent)
		protected.POST("/agents/:id/reset-session", handlers.ResetAgentSession)

		// CRM en vivo — puente en tiempo real con el bot de WhatsApp del agente
		protected.GET("/agents/:id/crm/stream", realtime.StreamAgentCRM)
		protected.POST("/agents/:id/crm/send", realtime.SendCRMMessage)
		protected.POST("/agents/:id/crm/control", realtime.ControlCRMConversation)

		// Mi Negocio / Sucursales
		protected.GET("/my-business", handlers.GetMyBusiness)
		protected.POST("/my-business", handlers.SaveMyBusiness)
		protected.GET("/my-business/:id", handlers.GetBranch)
		protected.POST("/my-business/branch", handlers.CreateBranch)
		protected.DELETE("/my-business/branch/:id", handlers.DeleteBranch)

		// Mi Dependencia / Oficinas gubernamentales
		protected.GET("/my-agency", handlers.GetMyAgency)
		protected.POST("/my-agency", handlers.SaveMyAgency)
		protected.GET("/my-agency/:id", handlers.GetAgencyOffice)
		protected.POST("/my-agency/office", handlers.CreateAgencyOffice)
		protected.DELETE("/my-agency/office/:id", handlers.DeleteAgencyOffice)

		// Upload de imágenes para servicios/productos
		protected.POST("/upload/service-image", storage.UploadServiceImage)
		protected.POST("/upload/menu", storage.UploadMenu)

		// ============================================
		// ⭐ APPOINTMENTS - CRUD completo (BD + Sheets sync)
		// ============================================
		protected.GET("/appointments", handlers.GetAppointments)
		protected.POST("/appointments", handlers.ActivityTracker("citas"), handlers.LiveNotify("citas", "optometria"), handlers.CreateManualAppointment)
		protected.PATCH("/appointments/:id/status", handlers.ActivityTracker("citas"), handlers.LiveNotify("citas", "optometria"), handlers.UpdateAppointmentStatus)
		protected.DELETE("/appointments/:id", handlers.ActivityTracker("citas"), handlers.LiveNotify("citas", "optometria"), handlers.DeleteAppointment)

		// ============================================
		// 🍕 ORDERS — Pedidos (giros de comida)
		// ============================================
		protected.GET("/orders", handlers.GetOrders)
		protected.POST("/orders", handlers.CreateOrder)
		protected.PATCH("/orders/:id/status", handlers.UpdateOrderStatus)
		protected.PATCH("/orders/:id/paid", handlers.MarkOrderPaid)
		protected.DELETE("/orders/:id", handlers.DeleteOrder)

		// Bot endpoints (no requieren JWT, usan BOT_API_TOKEN)
		router.POST("/api/bot/orders", handlers.CreateBotOrder)
		// Tienda por botones del bot (catálogo del Inventario, carrito y pagos)
		router.GET("/api/bot/shop/catalog", handlers.BotShopCatalog)
		router.POST("/api/bot/shop/order", handlers.BotShopOrder)
		router.POST("/api/bot/shop/attachment", handlers.BotShopAttachment)
		// Bot administrador de Telegram (Managed Bots): Telegram manda aquí
		// los avisos; se valida con X-Telegram-Bot-Api-Secret-Token.
		router.POST("/api/telegram/manager/webhook", handlers.TelegramManagerWebhook)
		router.POST("/api/bot/appointments", handlers.CreateBotAppointment)
		router.GET("/api/bot/business-config/:agent_id", handlers.GetBotBusinessConfig)
		// Ópticas: "¿ya están mis lentes?" → en qué paso va su trabajo
		router.GET("/api/bot/lab-status", handlers.BotLabStatus)
		router.GET("/api/bot/availability", handlers.BotAvailability)

		// CRM en vivo — el bot se conecta aquí y queda enganchado al hub
		router.GET("/ws/bot/crm", realtime.BotCRMSocket)

		// ============================================
		// 🔀 FLOWS — Flujos de automatización (gubernamental)
		// ============================================
		flowHandler := handlers.NewFlowHandler(config.DB)
		protected.GET("/flows", flowHandler.ListFlows)
		protected.POST("/flows", flowHandler.CreateFlow)
		protected.PUT("/flows/:id", flowHandler.UpdateFlow)
		protected.DELETE("/flows/:id", flowHandler.DeleteFlow)
		protected.POST("/flows/:id/toggle", flowHandler.ToggleFlow)

		// Client History
		protected.GET("/client-history", handlers.GetHistorial)
		protected.GET("/client-history/client/:phone", handlers.GetHistorialCliente)

		// Services Statistics
		protected.GET("/services/statistics", handlers.GetServicesDashboardStats)

		// Billing GCP (costos BigQuery)
		protected.GET("/billing/data", handlers.GetBillingData)

		// Billing Suscripciones y Pagos Stripe
		protected.GET("/billing/info", handlers.GetBillingInfo)
		protected.GET("/billing/payments", handlers.GetBillingPayments)
		protected.POST("/billing/cancel", handlers.CancelSubscription)

		// Payment Methods
		protected.GET("/billing/payment-methods", handlers.GetPaymentMethods)
		protected.POST("/billing/payment-methods", handlers.AddPaymentMethod)
		protected.PUT("/billing/payment-methods/:id", handlers.UpdatePaymentMethod)
		protected.POST("/billing/payment-methods/:id/default", handlers.SetDefaultPaymentMethod)
		protected.DELETE("/billing/payment-methods/:id", handlers.DeletePaymentMethod)

		// Chatwoot
		protected.GET("/chatwoot/info", handlers.GetChatwootInfo)

		// Stripe - Pagos de suscripción Attomos
		protected.POST("/stripe/checkout", handlers.CreateCheckoutSession)
		protected.POST("/stripe/confirm", handlers.ConfirmPayment)
		protected.GET("/stripe/public-key", handlers.GetStripePublicKey)

		// Recibos PDF
		protected.GET("/billing/receipt/:id", handlers.GetReceiptPDF)

		// Select Plan
		protected.POST("/select-plan", handlers.SelectPlan)

		// ============================================
		// GOOGLE INTEGRATION - Calendar & Sheets
		// ============================================
		if googleIntegrationHandler != nil {
			protected.GET("/google/connect", googleIntegrationHandler.InitiateGoogleIntegration)
			protected.GET("/google/callback", googleIntegrationHandler.HandleGoogleCallback)
			protected.GET("/google/status/:agent_id", googleIntegrationHandler.GetIntegrationStatus)
			protected.POST("/google/disconnect/:agent_id", googleIntegrationHandler.DisconnectGoogle)
			protected.POST("/google/appointments", googleIntegrationHandler.CreateAppointment)
		}

		// ============================================
		// 📦 INVENTARIO — sidebar → Inventario (Artículos, Categorías,
		// Ajustes, Movimientos). Mismas rutas que el panel de Avante.
		// ============================================
		inv := protected.Group("/inventario", handlers.LiveNotify("inventario"), handlers.ActivityTracker("inventario"))
		{
			inv.GET("/articulos", handlers.InvListItems)
			inv.POST("/articulos", handlers.InvCreateItem)
			inv.PUT("/articulos/:id", handlers.InvUpdateItem)
			inv.DELETE("/articulos/:id", handlers.InvDeleteItem)
			inv.POST("/articulos/:id/ajustar", handlers.InvAdjustItem)
			inv.GET("/articulos/:id/fotos", handlers.InvListPhotos)
			inv.POST("/articulos/:id/fotos", handlers.InvUploadPhotos)
			inv.DELETE("/fotos/:fotoId", handlers.InvDeletePhoto)
			inv.POST("/fotos/:fotoId/principal", handlers.InvPhotoMain)
			inv.GET("/departamentos", handlers.InvListDepartments)
			inv.POST("/departamentos", handlers.InvCreateDepartment)
			inv.PUT("/departamentos/:id", handlers.InvRenameDepartment)
			inv.DELETE("/departamentos/:id", handlers.InvDeleteDepartment)
			inv.GET("/categorias", handlers.InvListCategories)
			inv.POST("/categorias", handlers.InvCreateCategory)
			inv.PUT("/categorias/:id", handlers.InvUpdateCategory)
			inv.DELETE("/categorias/:id", handlers.InvDeleteCategory)
			inv.GET("/ajustes", handlers.InvListAdjustments)
			inv.GET("/ajustes/:id", handlers.InvGetAdjustment)
			inv.POST("/ajustes", handlers.InvApplyAdjustment)
			inv.GET("/movimientos", handlers.InvListMovements)
			// Solo ópticas
			inv.GET("/tipos-armazon", handlers.InvFrameTypes)
			inv.POST("/tipos-armazon", handlers.InvCreateFrameType)
			inv.PUT("/tipos-armazon/:id", handlers.InvRenameFrameType)
			inv.DELETE("/tipos-armazon/:id", handlers.InvDeleteFrameType)
			inv.GET("/colores", handlers.InvListColors)
			inv.POST("/colores", handlers.InvCreateColor)
			inv.GET("/materiales", handlers.InvListMaterials)
			inv.POST("/materiales", handlers.InvCreateMaterial)
			inv.PUT("/materiales/:id", handlers.InvUpdateMaterial)
			inv.DELETE("/materiales/:id", handlers.InvDeleteMaterial)
			inv.DELETE("/colores/:id", handlers.InvDeleteColor)
			// Mismo precio / promoción para toda una categoría o un material.
			inv.GET("/reglas", handlers.InvListRules)
			inv.POST("/grupo", handlers.InvApplyGroup)
			inv.DELETE("/reglas/:id", handlers.InvDeleteRule)
			// Solo el dueño: borrar de un jalón y ver lo que se borró.
			inv.POST("/articulos/eliminar", handlers.InvDeleteItemsBulk)
			inv.POST("/movimientos/eliminar", handlers.InvDeleteMovements)
			inv.GET("/movimientos/borrados", handlers.InvListMovDeleted)
		}

		// Laboratorio (ópticas) — handlers/laboratorio.go
		lab := protected.Group("/laboratorio", handlers.LiveNotify("lab", "optometria", "pos"), handlers.ActivityTracker("lab"))
		{
			lab.GET("/pedidos", handlers.LabListOrders)
			lab.PATCH("/pedidos/:id/estado", handlers.LabSetStatus)
			lab.PUT("/pedidos/:id/notas", handlers.LabSetNotes)
			lab.PUT("/pedidos/:id/externo", handlers.LabSetExterno)
			lab.PUT("/pedidos/:id/entrega", handlers.LabSetEntrega)
			lab.PUT("/pedidos/:id/express", handlers.LabSetExpress)
			lab.GET("/pedidos/:id/historial", handlers.LabOrderHistory)
			lab.POST("/limpiar", handlers.LabClearColumn)
			lab.POST("/escanear", handlers.LabScan)
			// La orden de laboratorio (hoja del optometrista) de cada trabajo.
			lab.GET("/hojas", handlers.LabSearchHojas)
			lab.GET("/hojas/:id", handlers.LabGetHoja)
			lab.PUT("/pedidos/:id/hoja", handlers.LabLinkHoja)
		}

		// Optometría (ópticas) — handlers/optometria.go
		opt := protected.Group("/optometria", handlers.LiveNotify("optometria", "lab"), handlers.ActivityTracker("optometria"))
		{
			opt.GET("/plantillas", handlers.OptListTemplates)
			opt.GET("/plantillas/activa", handlers.OptActiveTemplate)
			opt.GET("/plantillas/laboratorio", handlers.OptLabTemplate)
			opt.GET("/plantillas/garantia", handlers.OptGarantiaTemplate)
			opt.GET("/plantillas/:id", handlers.OptGetTemplate)
			opt.POST("/plantillas", handlers.OptCreateTemplate)
			opt.PUT("/plantillas/:id", handlers.OptUpdateTemplate)
			opt.POST("/plantillas/:id/activar", handlers.OptActivateTemplate)
			opt.DELETE("/plantillas/:id", handlers.OptDeleteTemplate)
			opt.GET("/examenes", handlers.OptListExams)
			opt.GET("/examenes/:id", handlers.OptGetExam)
			opt.POST("/examenes", handlers.OptCreateExam)
			opt.PUT("/examenes/:id", handlers.OptUpdateExam)
			opt.DELETE("/examenes/:id", handlers.OptDeleteExam)
			opt.GET("/pacientes", handlers.OptSearchPatients)
			opt.GET("/pacientes/directorio", handlers.OptPatientDirectory)
			opt.GET("/pacientes/ficha", handlers.OptPatientFile)
			opt.PUT("/pacientes/antecedentes", handlers.OptSaveAntecedentes)
			opt.GET("/ordenes-lab", handlers.OptListSheets)
			opt.GET("/ordenes-lab/siguiente-folio", handlers.OptNextFolio)
			opt.GET("/ordenes-lab/:id", handlers.OptGetSheet)
			opt.POST("/ordenes-lab", handlers.OptCreateSheet)
			opt.PUT("/ordenes-lab/:id", handlers.OptUpdateSheet)
			opt.DELETE("/ordenes-lab/:id", handlers.OptDeleteSheet)
			opt.GET("/garantias/resumen", handlers.OptGarantiasResumen)
			opt.GET("/ventas-pendientes", handlers.OptVentasPendientes)
			opt.POST("/ventas-pendientes/:id/sin-orden", handlers.OptVentaSinOrden)
			opt.GET("/citas-hoy", handlers.OptCitasHoy)
			opt.GET("/cambio-nombre", handlers.OptPreviewNameSync)
		}

		// Mis citas (portado de Citas de Avante) — handlers/appointments_panel.go
		citas := protected.Group("/citas", handlers.LiveNotify("citas", "optometria"), handlers.ActivityTracker("citas"))
		{
			citas.GET("/horarios", handlers.CitasHours)
			citas.GET("/compartir", handlers.CitasShareLinks)
			citas.GET("/horarios/ocupadas", handlers.CitasOccupied)
			citas.GET("/etiquetas", handlers.CitasTags)
			citas.GET("/seguimiento", handlers.CitasFollowups)
			citas.POST("", handlers.CitasCreate)
			citas.PUT("/:id", handlers.CitasUpdate)
			citas.PATCH("/:id/estado", handlers.CitasSetStatus)
			citas.DELETE("/:id", handlers.CitasDelete)
			citas.PUT("/:id/etiqueta", handlers.CitasSetTag)
			citas.PUT("/:id/seguimiento", handlers.CitasSetFollowup)
		}

		// ============================================
		// 🧾 PUNTO DE VENTA — sidebar → Punto de venta (Punto de venta,
		// Ventas, Corte de caja). Las ventas descuentan el Inventario.
		// ============================================
		pos := protected.Group("/pos", handlers.LiveNotify("pos", "lab", "optometria", "inventario", "citas"), handlers.ActivityTracker("pos"))
		{
			pos.GET("/inventario", handlers.PosSearchInventory)
			pos.GET("/estados", handlers.PosOrderStatuses)
			pos.POST("/ventas/:id/pedido", handlers.PosCreatePedido)
			pos.PUT("/ventas/:id/pedido/estado", handlers.PosSetPedidoStatus)
			pos.GET("/clientes", handlers.PosListClients)
			pos.GET("/clientes/siguiente", handlers.PosNextClientNumero)
			pos.POST("/clientes", handlers.PosCreateClient)
			pos.PUT("/clientes/:id", handlers.PosUpdateClient)
			pos.GET("/clientes/:id/creditos", handlers.PosClientCredits)
			pos.GET("/clientes/:id/ultima-venta", handlers.PosClientLastSale)
			pos.GET("/clientes/:id/perfil", handlers.PosClientPerfil)
			pos.GET("/citas-hoy", handlers.PosCitasHoy)
			pos.GET("/ventas/por-material", handlers.PosVentasPorMaterial)
			pos.GET("/ventas", handlers.PosListSales)
			pos.GET("/ventas/:id", handlers.PosGetSale)
			pos.POST("/ventas", handlers.PosCreateSale)
			pos.POST("/ventas/:id/cancelar", handlers.PosCancelSale)
			pos.POST("/creditos/:id/abonos", handlers.PosAddPayment)
			pos.DELETE("/abonos/:id", handlers.PosCancelPayment)
			pos.GET("/ticket-plantilla", handlers.PosGetTicketTemplate)
			pos.PUT("/ticket-plantilla", handlers.PosSaveTicketTemplate)
		}
		caja := protected.Group("/caja", handlers.LiveNotify("pos"), handlers.ActivityTracker("caja"))
		{
			caja.GET("/estado", handlers.CajaEstadoAPI)
			caja.GET("/cortes", handlers.CajaListCortes)
			caja.POST("/cortes", handlers.CajaSaveCorte)
			caja.GET("/cortes/:id", handlers.CajaGetCorte)
			caja.POST("/cortes/:id/email", handlers.CajaEmailCorte)
			caja.GET("/propinas", handlers.CajaPropinasAPI)
			caja.POST("/propinas", handlers.CajaSavePropinas)
			caja.GET("/movimientos", handlers.CajaListMovimientos)
			caja.POST("/movimientos", handlers.CajaCreateMovimiento)
			caja.POST("/movimientos/:id/cancelar", handlers.CajaCancelMovimiento)
			caja.GET("/config", handlers.CajaConfigAPI)
			caja.PUT("/config", handlers.CajaSaveConfig)
		}

		// ============================================
		// GEMINI AI INTEGRATION
		// ============================================
		protected.POST("/gemini/save-key/:agent_id", handlers.SaveGeminiKey)
		protected.DELETE("/gemini/remove-key/:agent_id", handlers.RemoveGeminiKey)
		protected.GET("/gemini/status/:agent_id", handlers.GetGeminiStatus)

		// ============================================
		// META WHATSAPP BUSINESS API - CREDENTIALS
		// ============================================
		protected.GET("/meta/credentials/status/:agent_id", handlers.GetMetaCredentialsStatus)
		protected.GET("/meta/diagnostico/:agent_id", handlers.MetaDiagnostico)
		protected.POST("/meta/credentials/save/:agent_id", handlers.SaveMetaCredentials)
		protected.DELETE("/meta/credentials/remove/:agent_id", handlers.RemoveMetaCredentials)
		protected.POST("/meta/send-test/:agent_id", handlers.SendMetaTestMessage)
		protected.GET("/meta/templates/:agent_id", handlers.ListMetaTemplates)

		// ============================================
		// 💳 PAYMENT CONFIG - Pasarela de pagos del bot (CLABE + Stripe Connect + Click/Payme)
		// ============================================
		protected.GET("/payment-config/:branch_id", handlers.GetPaymentConfig)
		protected.POST("/payment-config/spei/:branch_id", handlers.SaveSPEIConfig)
		protected.DELETE("/payment-config/spei/:branch_id", handlers.RemoveSPEIConfig)
		protected.POST("/payment-config/stripe/connect/:branch_id", handlers.InitiateStripeConnect)
		protected.DELETE("/payment-config/stripe/:branch_id", handlers.DisconnectStripeConnect)
		protected.POST("/payment-config/click/:branch_id", handlers.SaveClickConfig)
		protected.DELETE("/payment-config/click/:branch_id", handlers.RemoveClickConfig)
		protected.POST("/payment-config/payme/:branch_id", handlers.SavePaymeConfig)
		protected.DELETE("/payment-config/payme/:branch_id", handlers.RemovePaymeConfig)
		protected.PATCH("/payment-config/settings/:branch_id", handlers.UpdatePaymentSettings)

		// ============================================
		// META WHATSAPP BUSINESS INTEGRATION (OAuth)
		// ============================================
		if metaWhatsAppHandler != nil {
			protected.GET("/meta/connect", metaWhatsAppHandler.InitiateConnection)
			protected.POST("/meta/embedded-signup/:agent_id", metaWhatsAppHandler.CompleteEmbeddedSignup)
			router.GET("/api/meta/callback", metaWhatsAppHandler.HandleCallback)
			protected.GET("/meta/status/:agent_id", metaWhatsAppHandler.GetConnectionStatus)
			protected.POST("/meta/disconnect/:agent_id", metaWhatsAppHandler.DisconnectWhatsApp)
		}
	}

	// Callback de Stripe Connect (redirect desde Stripe, sin JWT)
	router.GET("/api/payment-config/stripe/callback", handlers.HandleStripeConnectCallback)

	// Bot Payment Link — autenticado con BOT_API_TOKEN (no JWT)
	router.POST("/api/payment-config/stripe/payment-link", handlers.CreateBotPaymentLink)
	router.GET("/api/payment-config/bot/:branch_id", handlers.GetBotPaymentConfig)

	// Bot Gubernamental — autenticado con BOT_API_TOKEN (no JWT)
	router.GET("/api/bot/agency-config/:branchId", handlers.GetAgencyConfigForBot)
	router.POST("/api/bot/inscriptions", handlers.SaveInscription)
	router.POST("/api/bot/quota-filled", handlers.QuotaFilled)

	// Proxy de imágenes — sirve recursos de Hetzner por HTTPS para evitar mixed content
	// (se deja por compatibilidad con URLs antiguas ya guardadas en BD)
	router.GET("/api/uploads/proxy", storage.ProxyUpload)

	// Proxy del bucket de Railway — los Buckets son privados, así que todo
	// archivo nuevo (fotos, menús) se sirve por aquí en vez de por proxy a Hetzner
	router.GET("/api/uploads/bucket", storage.ProxyBucketFile)

	// ============================================
	// PÁGINAS WEB
	// ============================================

	router.GET("/select-plan", middleware.AuthRequired(), handlers.GetSelectPlanPage)

	router.GET("/dashboard", middleware.AuthRequired(), func(c *gin.Context) {
		// Clientes que solo pagan el software (white label): su panel es "Mi sistema".
		if u, ok := c.Get("user"); ok {
			if user, ok := u.(*models.User); ok && handlers.IsSoftwareOnlyUser(user.ID) {
				c.Redirect(302, "/mi-sistema")
				return
			}
		}
		c.HTML(200, "dashboard.html", nil)
	})

	// White label: el sistema del cliente, su dominio y su consumo
	router.GET("/mi-sistema", middleware.AuthRequired(), handlers.MiSistemaPage)

	router.GET("/my-agents", middleware.AuthRequired(), func(c *gin.Context) {
		c.HTML(200, "my-agents.html", nil)
	})

	router.GET("/agents/:id", middleware.AuthRequired(), func(c *gin.Context) {
		c.HTML(200, "agent-details.html", nil)
	})

	// Laboratorio (ópticas) — handlers/laboratorio.go
	router.GET("/laboratorio", middleware.AuthRequired(), handlers.LabPage)
	// Antes tenía pestañas: los links viejos llevan al tablero.
	router.GET("/laboratorio/trabajos", middleware.AuthRequired(), func(c *gin.Context) { c.Redirect(302, "/laboratorio") })

	// Optometría (ópticas) — handlers/optometria.go
	router.GET("/optometria", middleware.AuthRequired(), func(c *gin.Context) { c.Redirect(302, "/optometria/examen-vista") })
	router.GET("/optometria/examen-vista", middleware.AuthRequired(), handlers.OptExamPage)
	router.GET("/optometria/historial-clinico", middleware.AuthRequired(), handlers.OptHistorialPage)
	router.GET("/optometria/ordenes-lab", middleware.AuthRequired(), handlers.OptOrdenesPage)
	router.GET("/optometria/garantias", middleware.AuthRequired(), handlers.OptGarantiasPage)
	router.GET("/optometria/plantilla-examen", middleware.AuthRequired(), handlers.OptPlantillaPage)
	router.GET("/optometria/nuevo", middleware.AuthRequired(), handlers.OptNuevoPage)
	// Ver un examen: se abre en el modal de Examen de la vista.
	router.GET("/optometria/examen/:id", middleware.AuthRequired(), handlers.OptExamRedirect)

	// Rastreo público de pedidos (clave en el ticket) — handlers/order_tracking.go
	router.GET("/rastreo", handlers.TrackingPage)
	router.GET("/pago/whatsapp", handlers.BotShopPaymentReturn) // regreso de Stripe (tienda del bot)
	// Página pública para agendar cita en un negocio (Citas → ⚙ Compartir)
	router.GET("/agendar/:id", handlers.BookingPage)
	router.GET("/api/agendar/:id", handlers.BookingInfo)
	router.GET("/api/agendar/:id/ocupadas", handlers.BookingOccupied)
	router.POST("/api/agendar/:id", handlers.BookingCreate)
	// Página pública del negocio + cuenta del cliente y Mis citas
	// (handlers/business_page.go): attomos.com/n/<nombre-del-negocio>
	router.GET("/n/:slug", handlers.NegocioPage)
	router.GET("/n/:slug/agendar", handlers.NegocioAgendarPage)
	router.GET("/n/:slug/entrar", handlers.NegocioAuthPage("entrar"))
	router.GET("/n/:slug/registro", handlers.NegocioAuthPage("registro"))
	router.GET("/n/:slug/mis-citas", handlers.NegocioMisCitasPage)
	router.POST("/api/n/:slug/registro", handlers.CustomerRegister)
	router.POST("/api/n/:slug/entrar", handlers.CustomerLogin)
	router.POST("/api/n/:slug/salir", handlers.CustomerLogout)
	router.GET("/api/n/:slug/yo", handlers.CustomerMe)
	router.GET("/api/n/:slug/mis-citas", handlers.MyCitasList)
	router.POST("/api/n/:slug/mis-citas/:id/cancelar", handlers.MyCitaCancel)
	router.POST("/api/n/:slug/mis-citas/:id/reagendar", handlers.MyCitaReschedule)
	// Entrada del equipo (ópticas) y la página Usuarios del dueño
	router.GET("/equipo/login", handlers.StaffLoginPage)
	router.POST("/api/equipo/login", handlers.StaffLogin)
	router.GET("/equipo", middleware.AuthRequired(), handlers.StaffPage)
	router.GET("/bitacora", middleware.AuthRequired(), handlers.BitacoraPage)
	router.GET("/api/rastreo", handlers.TrackingAPI)

	// Mis citas: la página se arma en el servidor (handlers/appointments_panel.go).
	router.GET("/appointments", middleware.AuthRequired(), handlers.AppointmentsPage)

	router.GET("/orders", middleware.AuthRequired(), func(c *gin.Context) {
		c.HTML(200, "orders.html", nil)
	})

	// El historial del bot se reemplazó por Historial clínico (Optometría).
	router.GET("/client-history", middleware.AuthRequired(), func(c *gin.Context) {
		c.Redirect(302, "/optometria/historial-clinico")
	})

	router.GET("/integrations", middleware.AuthRequired(), func(c *gin.Context) {
		c.HTML(200, "integrations.html", nil)
	})

	router.GET("/crm", middleware.AuthRequired(), func(c *gin.Context) {
		c.HTML(200, "crm.html", nil)
	})

	router.GET("/business-portfolio", middleware.AuthRequired(), func(c *gin.Context) {
		c.HTML(200, "business-portfolio.html", nil)
	})

	router.GET("/login", func(c *gin.Context) {
		c.HTML(200, "login.html", gin.H{
			"title": "Attomos",
		})
	})

	router.GET("/register", func(c *gin.Context) {
		c.HTML(200, "register.html", gin.H{
			"title": "Attomos",
		})
	})

	router.GET("/agents", func(c *gin.Context) {
		c.HTML(200, "agents.html", gin.H{
			"title": "Agentes - Attomos",
		})
	})

	// Blog: lista, artículo (y /blog/feed.xml), imágenes y SEO.
	router.GET("/blog", handlers.BlogList)
	router.GET("/blog/:slug", handlers.BlogDetail)
	router.GET("/media/blog/:key", handlers.ServeBlogImage)
	router.GET("/sitemap.xml", handlers.Sitemap)
	router.GET("/robots.txt", handlers.RobotsTxt)

	router.GET("/pricing", func(c *gin.Context) {
		c.HTML(200, "pricing.html", gin.H{
			"title": "Precios - Attomos",
		})
	})

	router.GET("/contact", func(c *gin.Context) {
		c.HTML(200, "contact.html", gin.H{
			"title": "Contacto - Attomos",
		})
	})

	// ============================================
	// PÁGINAS LEGALES
	// ============================================
	router.GET("/terms", func(c *gin.Context) {
		c.HTML(200, "terms.html", gin.H{
			"title": "Términos y Condiciones - Attomos",
		})
	})

	router.GET("/privacy", func(c *gin.Context) {
		c.HTML(200, "privacy.html", gin.H{
			"title": "Política de Privacidad - Attomos",
		})
	})

	// ============================================
	// PÁGINAS PROTEGIDAS
	// ============================================

	router.GET("/onboarding", middleware.AuthRequired(), func(c *gin.Context) {
		c.HTML(200, "onboarding.html", nil)
	})

	router.GET("/billing", middleware.AuthRequired(), func(c *gin.Context) {
		c.HTML(200, "billing.html", nil)
	})

	router.GET("/billing/payment-method", middleware.AuthRequired(), handlers.GetPaymentMethodPage)

	router.GET("/plans", middleware.AuthRequired(), handlers.GetPlansPage)

	router.GET("/checkout", middleware.AuthRequired(), func(c *gin.Context) {
		c.HTML(200, "checkout.html", nil)
	})

	router.GET("/settings", middleware.AuthRequired(), func(c *gin.Context) {
		c.HTML(200, "settings.html", nil)
	})

	router.GET("/my-business", middleware.AuthRequired(), func(c *gin.Context) {
		c.HTML(200, "my-business.html", nil)
	})

	// Inventario (sidebar → Inventario): 4 pestañas, una página por pestaña.
	router.GET("/inventory", middleware.AuthRequired(), func(c *gin.Context) {
		c.Redirect(302, "/inventory/articulos")
	})
	router.GET("/inventory/articulos", middleware.AuthRequired(), handlers.InventoryItemsPage)
	router.GET("/inventory/categorias", middleware.AuthRequired(), handlers.InventoryCategoriesPage)
	// Ya no hay departamentos: el link viejo lleva a Categorías.
	router.GET("/inventory/departamentos", func(c *gin.Context) { c.Redirect(301, "/inventory/categorias") })
	router.GET("/inventory/ajustes", middleware.AuthRequired(), handlers.InventoryAdjustmentsPage)
	router.GET("/inventory/movimientos", middleware.AuthRequired(), handlers.InventoryMovementsPage)
	// Fotos de artículos (solo el dueño) y reporte público firmado de un ajuste.
	router.GET("/media/inventario/foto/:fotoId", middleware.AuthRequired(), handlers.ServeInvPhoto)
	router.GET("/inventory/ajuste/:id/:sig", handlers.PublicAdjustmentPage)

	// Punto de venta (sidebar → Punto de venta): 3 pestañas.
	router.GET("/pos", middleware.AuthRequired(), func(c *gin.Context) {
		c.Redirect(302, "/pos/punto-de-venta")
	})
	router.GET("/pos/punto-de-venta", middleware.AuthRequired(), handlers.PosSalePage)
	router.GET("/pos/ventas", middleware.AuthRequired(), handlers.PosSalesPage)
	router.GET("/pos/corte-de-caja", middleware.AuthRequired(), handlers.PosCajaPage)
	router.GET("/pos/consultas", middleware.AuthRequired(), handlers.PosConsultasPage)
	router.GET("/pos/plantillas", middleware.AuthRequired(), handlers.PosPlantillasPage)
	// Ticket digital (público, firmado) para mandarlo por WhatsApp.
	router.GET("/pos/ticket/:uid/:folio/:sig", handlers.PublicTicketPage)
	router.GET("/api/pos-ticket/:uid/:folio/:sig", handlers.PublicTicketData)

	router.GET("/my-agency", middleware.AuthRequired(), func(c *gin.Context) {
		c.HTML(200, "my-agency.html", nil)
	})

	router.GET("/flows", middleware.AuthRequired(), func(c *gin.Context) {
		c.HTML(200, "flows.html", nil)
	})

	router.GET("/notifications", middleware.AuthRequired(), func(c *gin.Context) {
		c.HTML(200, "notifications.html", nil)
	})

	// ============================================
	// RECOVER PASSWORD (PÚBLICAS — sin autenticación)
	// ============================================
	router.GET("/recover-password", func(c *gin.Context) {
		c.HTML(200, "recover-password.html", gin.H{
			"title": "Recuperar Contraseña - Attomos",
		})
	})

	// API — el usuario no está autenticado, va fuera del grupo protected
	router.POST("/api/user/password-reset", handlers.RequestPasswordReset)
	router.POST("/api/user/password-reset/verify", handlers.VerifyPasswordResetCode)
	router.POST("/api/user/password-reset/confirm", handlers.ResetPassword)

	// ============================================
	// ADMIN PANEL
	// ============================================

	// Login público del admin
	router.GET("/admin/login", func(c *gin.Context) {
		c.HTML(200, "admin/login.html", gin.H{
			"title": "Admin — Attomos",
		})
	})
	router.POST("/admin/api/login", admin.AdminLogin)

	// Rutas protegidas del admin
	adminGroup := router.Group("/admin")
	adminGroup.Use(middleware.AdminRequired())
	{
		adminGroup.GET("/database-admin", func(c *gin.Context) {
			c.HTML(200, "admin-database", nil)
		})
		adminGroup.GET("/invoices", func(c *gin.Context) {
			c.HTML(200, "admin-invoices", nil)
		})
		adminGroup.GET("/sellers", func(c *gin.Context) {
			c.HTML(200, "admin-sellers", nil)
		})
		adminGroup.GET("/metrics", func(c *gin.Context) {
			c.HTML(200, "admin-metrics", nil)
		})
		// Planes por giro: precio dinámico, costos y ganancia
		adminGroup.GET("/plans", func(c *gin.Context) {
			c.HTML(200, "admin-plans", nil)
		})
		adminGroup.GET("/api/vertical-plans", handlers.AdminGetVerticalPlans)
		adminGroup.POST("/api/vertical-plans", handlers.AdminSaveVerticalPlan)
		adminGroup.PUT("/api/vertical-plans/:id", handlers.AdminSaveVerticalPlan)
		adminGroup.DELETE("/api/vertical-plans/:id", handlers.AdminDeleteVerticalPlan)
		// White label: proyecto de Railway de cada cliente y su consumo
		adminGroup.GET("/projects", handlers.AdminProjectsPage)
		adminGroup.GET("/api/client-projects", handlers.AdminListClientProjects)
		adminGroup.POST("/api/client-projects", handlers.AdminCreateClientProject)
		adminGroup.PUT("/api/client-projects/:id", handlers.AdminUpdateClientProject)
		adminGroup.POST("/api/client-projects/:id/link", handlers.AdminLinkClientProject)
		adminGroup.POST("/api/client-projects/:id/sync", handlers.AdminSyncClientProject)
		adminGroup.GET("/api/client-projects/:id/charges", handlers.AdminClientProjectCharges)
		// Blog
		adminGroup.GET("/blog", handlers.AdminBlogPage)
		adminGroup.GET("/blog/nuevo", handlers.AdminBlogForm)
		adminGroup.GET("/blog/:id/editar", handlers.AdminBlogForm)
		adminGroup.POST("/api/blog", handlers.AdminBlogSave)
		adminGroup.PUT("/api/blog/:id", handlers.AdminBlogSave)
		adminGroup.DELETE("/api/blog/:id", handlers.AdminBlogDelete)
		adminGroup.POST("/api/blog-imagen", handlers.AdminBlogUploadImage)
		adminGroup.POST("/api/blog-categorias", handlers.AdminBlogCategoryCreate)
		adminGroup.DELETE("/api/blog-categorias/:id", handlers.AdminBlogCategoryDelete)
		adminGroup.POST("/api/blog-etiquetas", handlers.AdminBlogTagCreate)
		adminGroup.DELETE("/api/blog-etiquetas/:id", handlers.AdminBlogTagDelete)

		adminGroup.GET("/api/metrics", admin.GetAdminMetrics)
		adminGroup.GET("/api/invoices", handlers.AdminGetInvoices)
		adminGroup.PATCH("/api/invoices/:id", handlers.AdminUpdateInvoiceStatus)
		adminGroup.POST("/api/logout", admin.AdminLogout)
		adminGroup.GET("/api/companies", admin.AdminGetCompanies)
		adminGroup.POST("/api/companies", admin.AdminCreateCompany)
		adminGroup.PUT("/api/companies/:id/plan", admin.AdminUpdateCompanyPlan)
		adminGroup.PUT("/api/companies/:id/email", admin.AdminUpdateCompanyEmail)
		adminGroup.PUT("/api/companies/:id/password", admin.AdminUpdateCompanyPassword)
		adminGroup.DELETE("/api/companies/:id", admin.AdminDeleteCompany)
	}

	// ============================================
	// HEALTH CHECK
	// ============================================

	router.GET("/health", func(c *gin.Context) {
		c.JSON(200, gin.H{
			"status":  "ok",
			"message": "Attomos API is running",
		})
	})

	// ============================================
	// INICIAR SERVIDOR
	// ============================================

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	log.Println("╔══════════════════════════════════════════════════════════╗")
	log.Printf("║ 🚀 Servidor Attomos iniciado exitosamente               ║")
	log.Printf("║ 📍 Puerto: %s                                           ║", port)
	log.Printf("║ 🌐 URL Local: http://localhost:%s                       ║", port)
	log.Println("║                                                          ║")
	log.Println("║ 📊 Arquitectura de Bots:                                 ║")
	log.Println("║    • Plan GRATUITO  → AtomicBot (Go + WhatsApp Web)     ║")
	log.Println("║    • Plan de PAGO   → OrbitalBot (Go + Meta API)        ║")
	log.Println("║                                                          ║")
	log.Println("║ 🔧 Tecnología:                                           ║")
	log.Println("║    • AtomicBot:  Servidor Compartido (€5/mes total)     ║")
	log.Println("║    • OrbitalBot: Servidor Individual (€5/mes c/u)       ║")
	log.Println("║                                                          ║")
	log.Println("║ ✅ Funcionalidades:                                      ║")
	log.Println("║    • Appointments integrado con Google Sheets           ║")
	log.Println("║    • Auto-actualización cada 30 segundos                ║")
	log.Println("║    • Webhook Proxy para Meta WhatsApp (OrbitalBot)      ║")
	log.Println("║    • Páginas legales: Términos y Privacidad             ║")
	log.Println("║    • 🍕 Orders en: /orders (giros de comida)            ║")
	log.Println("║    • 🎓 Academy en: /academy                            ║")
	log.Println("║    • 💰 Finance en: /finance                            ║")
	log.Println("╚══════════════════════════════════════════════════════════╝")

	if err := router.Run(":" + port); err != nil {
		log.Fatal("❌ Error al iniciar servidor:", err)
	}
}
