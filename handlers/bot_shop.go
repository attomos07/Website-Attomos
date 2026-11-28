package handlers

// bot_shop.go — Tienda por botones del bot de WhatsApp Business (OrbitalBot).
//
// El cliente navega el Inventario del negocio desde WhatsApp (categorías →
// artículos → ficha con fotos), arma un carrito o compra directo, y paga:
//
//   - Tarjeta: link de Stripe Checkout en la cuenta conectada del negocio.
//     Al pagar, la página /pago/whatsapp confirma el pedido; además, un
//     revisor en segundo plano confirma los pagos de quien cerró la página
//     antes de regresar (y cancela los links que vencieron).
//   - Transferencia: se mandan los datos SPEI; el cliente manda la foto del
//     comprobante y el negocio lo marca como pagado desde Mis ventas.
//   - Efectivo en tienda: se aparta solo el mismo día. Si no pasa a pagar,
//     al día siguiente se cancela y el artículo regresa al Inventario.
//
// En los tres casos el pedido se abre en Mis ventas y el Inventario se
// descuenta de una vez (apartado); si se cancela, regresa.
//
// Rutas (las del bot se autentican con BOT_API_TOKEN):
//   GET  /api/bot/shop/catalog?agentId=     catálogo en vivo
//   POST /api/bot/shop/order                 crear pedido + forma de pago
//   POST /api/bot/shop/attachment            comprobante o receta (foto)
//   GET  /pago/whatsapp?o=&session_id=       regreso de Stripe
//   PATCH /api/orders/:id/paid               (panel) marcar como pagado

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"attomos/config"
	"attomos/models"
	"attomos/realtime"
	"attomos/storage"

	"github.com/gin-gonic/gin"
	stripe "github.com/stripe/stripe-go/v78"
	"github.com/stripe/stripe-go/v78/checkout/session"
)

const (
	shopRefCash     = "apartado:"     // + fecha (YYYY-MM-DD, Hermosillo)
	shopRefTransfer = "transferencia" // espera comprobante
	shopMaxLines    = 30
	shopMaxUpload   = 8 << 20
)

var shopLoc = func() *time.Location {
	if l, err := time.LoadLocation("America/Hermosillo"); err == nil {
		return l
	}
	return time.FixedZone("MST", -7*3600)
}()

func shopToday() string { return time.Now().In(shopLoc).Format("2006-01-02") }

func shopBotAuth(c *gin.Context) bool {
	tok := os.Getenv("BOT_API_TOKEN")
	if tok == "" || c.GetHeader("Authorization") != "Bearer "+tok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "No autorizado"})
		return false
	}
	return true
}

func shopAgent(id uint) (*models.Agent, error) {
	var a models.Agent
	if err := config.DB.First(&a, id).Error; err != nil {
		return nil, err
	}
	return &a, nil
}

/* ---------------- catálogo ---------------- */

type shopItem struct {
	ID            int64    `json:"id"`
	Title         string   `json:"title"`
	Description   string   `json:"description"`
	Marca         string   `json:"marca"`
	Clave         string   `json:"clave"`
	Depto         string   `json:"depto"`
	Categoria     string   `json:"categoria"`
	Kind          string   `json:"kind"` // servicio | armazon | mica | contacto | accesorio
	Service       bool     `json:"service"`
	Price         float64  `json:"price"`
	OriginalPrice float64  `json:"originalPrice"` // > 0 = trae promoción
	PromoEnd      string   `json:"promoEnd"`
	Stock         int      `json:"stock"` // -1 = servicio (sin existencia)
	Available     bool     `json:"available"`
	TipoArmazon   string   `json:"tipoArmazon"`
	Colors        []string `json:"colors"`
	MicaTipo      string   `json:"micaTipo"`
	Materials     []string `json:"materials"`
	Tag           string   `json:"tag"`
	Images        []string `json:"images"`
}

func shopKind(it models.InvBotItem) string {
	if it.Servicio {
		return "servicio"
	}
	t := strings.ToLower(it.Depto + " " + it.Categoria + " " + it.Descripcion)
	switch {
	case it.MicaTipo != "" || strings.Contains(t, "mica"):
		return "mica"
	case it.TipoArmazon != "" || strings.Contains(t, "armaz"):
		return "armazon"
	case strings.Contains(t, "contacto"):
		return "contacto"
	}
	return "accesorio"
}

func shopCatalog(userID uint) ([]shopItem, error) {
	items, err := models.ListInvItemsForBot(userID, 500)
	if err != nil {
		return nil, err
	}
	out := make([]shopItem, 0, len(items))
	for _, it := range items {
		s := shopItem{
			ID: it.ID, Title: it.Nombre(), Description: it.VentaDesc, Marca: strings.TrimSpace(it.Marca), Clave: it.Clave,
			Depto: it.Depto, Categoria: it.Categoria, Kind: shopKind(it), Service: it.Servicio,
			Price: it.Precio, Stock: it.Existencia, Available: it.Servicio || it.Existencia > 0,
			TipoArmazon: it.TipoArmazon, MicaTipo: it.MicaTipo, Materials: it.Materiales, Tag: it.Etiqueta,
			Colors: []string{}, Images: []string{},
		}
		if s.Depto == "SIN DEFINIR" {
			s.Depto = ""
		}
		if it.Servicio {
			s.Stock = -1
		}
		if it.Color != "" {
			s.Colors = append(s.Colors, it.Color)
		}
		s.Colors = append(s.Colors, it.Extras...)
		if s.Materials == nil {
			s.Materials = []string{}
		}
		if it.PromoEstado == "activa" && it.PromoPrecio > 0 {
			s.OriginalPrice, s.Price = it.Precio, it.PromoPrecio
			if len(it.PromoFin) >= 10 {
				s.PromoEnd = it.PromoFin[:10]
			}
		}
		for _, k := range it.PhotoKeys {
			s.Images = append(s.Images, shopPublicURL(k))
		}
		out = append(out, s)
	}
	return out, nil
}

func shopBaseURL() string {
	b := strings.TrimRight(os.Getenv("BASE_URL"), "/")
	if b == "" {
		b = "http://localhost:8080"
	}
	return b
}

func shopPublicURL(key string) string {
	return shopBaseURL() + "/api/uploads/bucket?key=" + url.QueryEscape(key)
}

// BotShopCatalog — GET /api/bot/shop/catalog?agentId=
func BotShopCatalog(c *gin.Context) {
	if !shopBotAuth(c) {
		return
	}
	id, _ := strconv.Atoi(c.Query("agentId"))
	agent, err := shopAgent(uint(id))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Agente no encontrado"})
		return
	}
	items, err := shopCatalog(agent.UserID)
	if err != nil {
		log.Printf("❌ [Tienda] catálogo del usuario %d: %v", agent.UserID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "No se pudo leer el inventario"})
		return
	}
	pay := shopPaymentConfig(agent)
	c.JSON(http.StatusOK, gin.H{
		"items": items,
		"payments": gin.H{
			"card":     pay != nil && pay.StripeEnabled && pay.StripeChargesEnabled && pay.StripeAccountID != "" && os.Getenv("STRIPE_SECRET_KEY") != "",
			"transfer": pay != nil && pay.SPEIEnabled && strings.TrimSpace(pay.CLABENumber) != "",
			"cash":     true,
		},
	})
}

func shopPaymentConfig(agent *models.Agent) *models.PaymentConfig {
	var cfg models.PaymentConfig
	q := config.DB.Where("user_id = ?", agent.UserID)
	if agent.BranchID > 0 {
		q = config.DB.Where("branch_id = ?", agent.BranchID)
	}
	if err := q.Order("id ASC").First(&cfg).Error; err != nil {
		return nil
	}
	return &cfg
}

/* ---------------- pedido ---------------- */

type shopOrderReq struct {
	AgentID uint   `json:"agentId"`
	Phone   string `json:"phone"`
	Name    string `json:"name"`
	Method  string `json:"method"` // card | transfer | cash
	Notes   string `json:"notes"`
	Items   []struct {
		ItemID int64  `json:"itemId"`
		Qty    int    `json:"qty"`
		Note   string `json:"note"`
	} `json:"items"`
}

func shopClip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		return string(r[:n])
	}
	return string(r)
}

// BotShopOrder — POST /api/bot/shop/order
func BotShopOrder(c *gin.Context) {
	if !shopBotAuth(c) {
		return
	}
	var in shopOrderReq
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Datos inválidos"})
		return
	}
	agent, err := shopAgent(in.AgentID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Agente no encontrado"})
		return
	}
	if len(in.Items) == 0 || len(in.Items) > shopMaxLines {
		c.JSON(http.StatusBadRequest, gin.H{"error": "El carrito está vacío."})
		return
	}
	pay := shopPaymentConfig(agent)
	switch in.Method {
	case "card":
		if pay == nil || !pay.StripeEnabled || !pay.StripeChargesEnabled || pay.StripeAccountID == "" || os.Getenv("STRIPE_SECRET_KEY") == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "El pago con tarjeta no está disponible."})
			return
		}
	case "transfer":
		if pay == nil || !pay.SPEIEnabled || strings.TrimSpace(pay.CLABENumber) == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "El pago por transferencia no está disponible."})
			return
		}
	case "cash":
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "Forma de pago inválida"})
		return
	}

	// Precios y existencia del servidor, nunca del bot.
	catalog, err := shopCatalog(agent.UserID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "No se pudo leer el inventario"})
		return
	}
	byID := map[int64]shopItem{}
	for _, it := range catalog {
		byID[it.ID] = it
	}
	want := map[int64]int{}
	var items models.OrderItems
	total := 0.0
	for _, l := range in.Items {
		it, ok := byID[l.ItemID]
		if !ok {
			c.JSON(http.StatusConflict, gin.H{"error": "Un artículo de tu carrito ya no está disponible.", "itemId": l.ItemID})
			return
		}
		q := l.Qty
		if q <= 0 {
			q = 1
		}
		if q > 99 {
			q = 99
		}
		if !it.Service {
			want[it.ID] += q
			if want[it.ID] > it.Stock {
				msg := fmt.Sprintf("Solo quedan %d de «%s».", it.Stock, it.Title)
				if it.Stock <= 0 {
					msg = fmt.Sprintf("«%s» se agotó.", it.Title)
				}
				c.JSON(http.StatusConflict, gin.H{"error": msg, "itemId": it.ID, "stock": it.Stock})
				return
			}
		}
		items = append(items, models.OrderItem{Name: it.Title, Quantity: q, Price: it.Price, ItemID: it.ID, Notes: shopClip(l.Note, 300)})
		total += it.Price * float64(q)
	}
	total = float64(int64(total*100+0.5)) / 100

	notes := []string{"Pedido por WhatsApp (tienda del bot)."}
	ref := ""
	switch in.Method {
	case "card":
		notes = append(notes, "Pago: tarjeta (link de Stripe).")
	case "transfer":
		notes = append(notes, "Pago: transferencia — esperando comprobante.")
		ref = shopRefTransfer
	case "cash":
		notes = append(notes, "Apartado para pagar en tienda HOY. Si no pasa hoy, se cancela solo y regresa al inventario.")
		ref = shopRefCash + shopToday()
	}
	if n := shopClip(in.Notes, 1500); n != "" {
		notes = append(notes, n)
	}
	name := shopClip(in.Name, 120)
	if name == "" || name == "Cliente" {
		name = "Cliente de WhatsApp"
	}
	agentID := agent.ID
	order := models.Order{
		UserID: agent.UserID, AgentID: &agentID,
		ClientName: name, ClientPhone: shopClip(in.Phone, 40),
		Items: items, Total: total, Notes: strings.Join(notes, "\n"),
		OrderType: models.OrderTypeLocalPickup, Status: models.OrderStatusPending, Source: models.OrderSourceAgent,
		PaymentMethod: in.Method, TrackingCode: orderNewTrackingCode(), ExternalRef: ref, EstimatedTime: 0,
	}
	if err := config.DB.Create(&order).Error; err != nil {
		log.Printf("❌ [Tienda] guardar pedido: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "No se pudo registrar el pedido"})
		return
	}
	orderApplyStock(&order, "Bot "+agent.Name)
	LivePublish(order.UserID, "pos", "lab")

	out := gin.H{"orderId": order.ID, "trackingCode": order.TrackingCode, "total": order.Total}
	switch in.Method {
	case "card":
		checkoutURL, err := shopCheckout(&order, pay)
		if err != nil {
			log.Printf("❌ [Tienda] Stripe pedido %d: %v", order.ID, err)
			shopCancel(&order, "no se pudo generar el pago", "")
			c.JSON(http.StatusBadGateway, gin.H{"error": "No se pudo generar el link de pago. Intenta con otra forma de pago."})
			return
		}
		out["checkoutUrl"] = checkoutURL
	case "transfer":
		out["clabe"] = strings.TrimSpace(pay.CLABENumber)
		out["bank"] = strings.TrimSpace(pay.BankName)
		out["accountName"] = strings.TrimSpace(pay.AccountName)
	}
	log.Printf("🛍️ [Tienda] Pedido %d (%s) $%.2f — %s — agente %d", order.ID, order.TrackingCode, order.Total, in.Method, agent.ID)
	c.JSON(http.StatusOK, out)
}

func shopCheckout(o *models.Order, pay *models.PaymentConfig) (string, error) {
	stripe.Key = os.Getenv("STRIPE_SECRET_KEY")
	lines := make([]*stripe.CheckoutSessionLineItemParams, 0, len(o.Items))
	for _, it := range o.Items {
		cents := int64(it.Price*100 + 0.5)
		if cents <= 0 {
			continue
		}
		lines = append(lines, &stripe.CheckoutSessionLineItemParams{
			PriceData: &stripe.CheckoutSessionLineItemPriceDataParams{
				Currency:   stripe.String("mxn"),
				UnitAmount: stripe.Int64(cents),
				ProductData: &stripe.CheckoutSessionLineItemPriceDataProductDataParams{
					Name: stripe.String(shopClip(it.Name, 120)),
				},
			},
			Quantity: stripe.Int64(int64(it.Quantity)),
		})
	}
	if len(lines) == 0 {
		return "", fmt.Errorf("pedido sin importe")
	}
	back := fmt.Sprintf("%s/pago/whatsapp?o=%d", shopBaseURL(), o.ID)
	params := &stripe.CheckoutSessionParams{
		PaymentMethodTypes: stripe.StringSlice([]string{"card"}),
		LineItems:          lines,
		Mode:               stripe.String(string(stripe.CheckoutSessionModePayment)),
		SuccessURL:         stripe.String(back + "&session_id={CHECKOUT_SESSION_ID}"),
		CancelURL:          stripe.String(back + "&cancel=1"),
		ExpiresAt:          stripe.Int64(time.Now().Add(23 * time.Hour).Unix()),
		Metadata: map[string]string{
			"source": "whatsapp_shop", "order_id": strconv.Itoa(int(o.ID)),
			"tracking_code": o.TrackingCode, "customer_phone": o.ClientPhone, "customer_name": o.ClientName,
		},
	}
	params.SetStripeAccount(pay.StripeAccountID)
	s, err := session.New(params)
	if err != nil {
		return "", err
	}
	o.ExternalRef = s.ID
	config.DB.Model(o).Update("external_ref", s.ID)
	return s.URL, nil
}

/* ---------------- avisos al cliente ---------------- */

// shopNotify manda un mensaje al cliente por el bot del agente (sin pausar
// al bot, a diferencia de cuando contesta una persona desde el CRM).
func shopNotify(o *models.Order, text string) {
	if o.AgentID == nil || o.ClientPhone == "" {
		return
	}
	if !realtime.CRMHub.SendToBot(*o.AgentID, realtime.CRMSendCommand{Type: "notify", Phone: o.ClientPhone, Text: text}) {
		log.Printf("⚠️  [Tienda] El bot del agente %d no está conectado; no se avisó al cliente del pedido %d", *o.AgentID, o.ID)
	}
}

func shopMoney(v float64) string {
	if v == float64(int64(v)) {
		return fmt.Sprintf("$%d", int64(v))
	}
	return fmt.Sprintf("$%.2f", v)
}

func shopMarkPaid(o *models.Order, by string) {
	now := time.Now()
	upd := map[string]interface{}{"paid": true, "paid_at": &now}
	if o.Status == models.OrderStatusPending {
		upd["status"] = models.OrderStatusConfirmed
		o.Status = models.OrderStatusConfirmed
	}
	if strings.HasPrefix(o.ExternalRef, shopRefCash) || o.ExternalRef == shopRefTransfer {
		upd["external_ref"] = "" // ya no lo revisa el cancelador de apartados
		o.ExternalRef = ""
	}
	config.DB.Model(o).Updates(upd)
	o.Paid, o.PaidAt = true, &now
	models.LogOrderStatus(o.UserID, o.ID, string(o.Status), "", by)
	LivePublish(o.UserID, "pos", "lab")
}

func shopCancel(o *models.Order, motivo, aviso string) {
	config.DB.Model(o).Updates(map[string]interface{}{"status": models.OrderStatusCancelled, "external_ref": ""})
	o.Status = models.OrderStatusCancelled
	orderReturnStock(o, motivo, "Tienda WhatsApp")
	models.LogOrderStatus(o.UserID, o.ID, string(o.Status), "", "Tienda WhatsApp")
	LivePublish(o.UserID, "pos", "lab")
	if aviso != "" {
		shopNotify(o, aviso)
	}
}

/* ---------------- confirmación del pago con tarjeta ---------------- */

// shopCheckCard revisa la sesión de Stripe del pedido. Regresa "paid",
// "expired", "open" o "error".
func shopCheckCard(o *models.Order) string {
	if o.Paid {
		return "paid"
	}
	if !strings.HasPrefix(o.ExternalRef, "cs_") || o.AgentID == nil {
		return "error"
	}
	agent, err := shopAgent(*o.AgentID)
	if err != nil {
		return "error"
	}
	pay := shopPaymentConfig(agent)
	if pay == nil || pay.StripeAccountID == "" {
		return "error"
	}
	stripe.Key = os.Getenv("STRIPE_SECRET_KEY")
	p := &stripe.CheckoutSessionParams{}
	p.SetStripeAccount(pay.StripeAccountID)
	s, err := session.Get(o.ExternalRef, p)
	if err != nil {
		log.Printf("⚠️  [Tienda] sesión de Stripe del pedido %d: %v", o.ID, err)
		return "error"
	}
	switch {
	case s.PaymentStatus == stripe.CheckoutSessionPaymentStatusPaid:
		// Recargar para no confirmar dos veces (página + revisor).
		var fresh models.Order
		if config.DB.First(&fresh, o.ID).Error == nil && fresh.Paid {
			*o = fresh
			return "paid"
		}
		shopMarkPaid(o, "Stripe")
		shopNotify(o, fmt.Sprintf("✅ *¡Pago recibido!*\n\nTu pedido *%s* por *%s* quedó pagado. Te avisamos por aquí cuando esté listo para recoger. 🙌", o.TrackingCode, shopMoney(o.Total)))
		return "paid"
	case s.Status == stripe.CheckoutSessionStatusExpired:
		if o.Status != models.OrderStatusCancelled {
			shopCancel(o, "el link de pago venció", fmt.Sprintf("⌛ El link de pago de tu pedido *%s* venció y lo cancelamos. Si todavía lo quieres, escríbenos *menú* y lo armamos de nuevo.", o.TrackingCode))
		}
		return "expired"
	}
	return "open"
}

var shopPageTpl = template.Must(template.New("pago").Parse(`<!DOCTYPE html>
<html lang="es"><head><meta charset="UTF-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title><link rel="icon" type="image/png" href="/static/images/attomos-favicon.png">
<style>
*{box-sizing:border-box;margin:0;padding:0}body{font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;background:#f8fafc;color:#1a1a1a;min-height:100vh;display:grid;place-items:center;padding:24px}
.card{background:#fff;border-radius:28px;box-shadow:0 18px 50px rgba(15,23,42,.12);padding:36px 28px;max-width:420px;width:100%;text-align:center}
.ico{width:72px;height:72px;border-radius:50%;display:grid;place-items:center;margin:0 auto 18px;font-size:34px}
.ok{background:rgba(16,185,129,.12)}.warn{background:rgba(245,158,11,.14)}.err{background:rgba(239,68,68,.12)}
h1{font-size:22px;margin-bottom:8px}p{color:#4b5563;line-height:1.55}.code{display:inline-block;margin:16px 0 4px;padding:6px 14px;border-radius:999px;background:#ecfeff;color:#0e7490;font-weight:700;letter-spacing:.04em}
a.btn{display:inline-flex;align-items:center;gap:8px;margin-top:22px;padding:13px 24px;border-radius:999px;background:#25d366;color:#fff;font-weight:700;text-decoration:none}
</style></head><body><main class="card">
<div class="ico {{.Cls}}">{{.Icon}}</div><h1>{{.Title}}</h1><p>{{.Text}}</p>
{{if .Code}}<div class="code">{{.Code}}</div>{{end}}
{{if .WA}}<div><a class="btn" href="{{.WA}}">Regresar a WhatsApp</a></div>{{end}}
</main></body></html>`))

// BotShopPaymentReturn — GET /pago/whatsapp?o=&session_id=  (regreso de Stripe)
func BotShopPaymentReturn(c *gin.Context) {
	id, _ := strconv.Atoi(c.Query("o"))
	var o models.Order
	data := map[string]string{"Cls": "err", "Icon": "⚠️", "Title": "No encontramos tu pedido", "Text": "Regresa a WhatsApp y escríbenos; con gusto te ayudamos."}
	found := id > 0 && config.DB.First(&o, id).Error == nil && strings.HasPrefix(o.ExternalRef, "cs_")
	if found {
		data["Code"] = o.TrackingCode
		if o.AgentID != nil {
			var a models.Agent
			if config.DB.Select("id, meta_display_number, phone_number, bot_type").First(&a, *o.AgentID).Error == nil {
				num := a.MetaDisplayNumber
				if num == "" && !a.IsTelegramBot() {
					num = a.PhoneNumber
				}
				num = strings.Map(func(r rune) rune {
					if r >= '0' && r <= '9' {
						return r
					}
					return -1
				}, num)
				if num != "" {
					data["WA"] = "https://wa.me/" + num
				}
			}
		}
		switch {
		case c.Query("cancel") == "1" && !o.Paid:
			data["Cls"], data["Icon"], data["Title"] = "warn", "↩️", "No se hizo el cargo"
			data["Text"] = "Tu pedido sigue apartado. Puedes volver a abrir el link desde WhatsApp para pagar, o elegir otra forma de pago escribiéndonos."
		default:
			switch shopCheckCard(&o) {
			case "paid":
				data["Cls"], data["Icon"], data["Title"] = "ok", "✅", "¡Pago recibido!"
				data["Text"] = "Gracias por tu compra. Te mandamos la confirmación por WhatsApp y te avisamos cuando tu pedido esté listo."
			case "expired":
				data["Cls"], data["Icon"], data["Title"] = "warn", "⌛", "El link de pago venció"
				data["Text"] = "Cancelamos el pedido. Si todavía lo quieres, escríbenos por WhatsApp y lo armamos de nuevo."
			default:
				data["Cls"], data["Icon"], data["Title"] = "warn", "⏳", "Estamos confirmando tu pago"
				data["Text"] = "En cuanto Stripe lo confirme te avisamos por WhatsApp. No tienes que hacer nada más."
			}
		}
	}
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.Header("Cache-Control", "no-store")
	c.Status(http.StatusOK)
	_ = shopPageTpl.Execute(c.Writer, data)
}

/* ---------------- revisor en segundo plano ---------------- */

// StartBotShopSweeper — cada 5 minutos: confirma pagos con tarjeta de
// quien no regresó a la página, cancela links vencidos y libera los
// apartados en efectivo de días anteriores.
func StartBotShopSweeper() {
	go func() {
		time.Sleep(45 * time.Second)
		t := time.NewTicker(5 * time.Minute)
		defer t.Stop()
		for {
			shopSweep()
			<-t.C
		}
	}()
}

func shopSweep() {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("❌ [Tienda] revisor: %v", r)
		}
	}()
	var cards []models.Order
	config.DB.Where("source = ? AND payment_method = ? AND paid = ? AND status = ? AND external_ref LIKE ? AND created_at > ?",
		models.OrderSourceAgent, "card", false, models.OrderStatusPending, "cs\\_%", time.Now().Add(-48*time.Hour)).
		Order("id ASC").Limit(60).Find(&cards)
	for i := range cards {
		shopCheckCard(&cards[i])
	}

	var cash []models.Order
	config.DB.Where("source = ? AND paid = ? AND status = ? AND external_ref LIKE ?",
		models.OrderSourceAgent, false, models.OrderStatusPending, shopRefCash+"%").
		Limit(200).Find(&cash)
	today := shopToday()
	for i := range cash {
		day := strings.TrimPrefix(cash[i].ExternalRef, shopRefCash)
		if day >= today {
			continue
		}
		shopCancel(&cash[i], "apartado vencido",
			fmt.Sprintf("Tu apartado *%s* venció porque no se pagó ayer en tienda, así que liberamos los artículos. Si todavía los quieres, escríbenos *menú*. 🙂", cash[i].TrackingCode))
	}
}

/* ---------------- comprobantes y recetas ---------------- */

func shopRandHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// BotShopAttachment — POST /api/bot/shop/attachment (multipart)
// agentId, phone, kind (comprobante|receta), orderId (opcional), file.
func BotShopAttachment(c *gin.Context) {
	if !shopBotAuth(c) {
		return
	}
	id, _ := strconv.Atoi(c.PostForm("agentId"))
	agent, err := shopAgent(uint(id))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Agente no encontrado"})
		return
	}
	fh, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Falta el archivo"})
		return
	}
	if fh.Size > shopMaxUpload {
		c.JSON(http.StatusBadRequest, gin.H{"error": "El archivo pesa más de 8 MB"})
		return
	}
	ctype := fh.Header.Get("Content-Type")
	ext := map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp", "application/pdf": ".pdf"}[ctype]
	if ext == "" {
		ext = strings.ToLower(filepath.Ext(fh.Filename))
		if ext != ".jpg" && ext != ".jpeg" && ext != ".png" && ext != ".webp" && ext != ".pdf" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Formato no permitido"})
			return
		}
	}
	f, err := fh.Open()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "No se pudo leer el archivo"})
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, shopMaxUpload+1))
	if err != nil || len(data) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "No se pudo leer el archivo"})
		return
	}
	if ctype == "" {
		ctype = http.DetectContentType(data)
	}
	kind := "receta"
	if c.PostForm("kind") == "comprobante" {
		kind = "comprobante"
	}
	key := fmt.Sprintf("pedidos/%d/%s-%s%s", agent.UserID, kind, shopRandHex(16), ext)
	if err := storage.UploadObject(c.Request.Context(), key, data, ctype); err != nil {
		log.Printf("❌ [Tienda] subir %s: %v", kind, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "No se pudo guardar el archivo"})
		return
	}
	link := shopPublicURL(key)

	if oid, _ := strconv.Atoi(c.PostForm("orderId")); oid > 0 {
		var o models.Order
		if config.DB.Where("id = ? AND user_id = ?", oid, agent.UserID).First(&o).Error == nil {
			label := "📎 Receta"
			if kind == "comprobante" {
				label = "📎 Comprobante de pago"
			}
			config.DB.Model(&o).Update("notes", strings.TrimSpace(o.Notes+"\n"+label+": "+link))
			LivePublish(o.UserID, "pos", "lab")
		}
	}
	c.JSON(http.StatusOK, gin.H{"url": link})
}

/* ---------------- panel: marcar como pagado ---------------- */

// MarkOrderPaid — PATCH /api/orders/:id/paid
func MarkOrderPaid(c *gin.Context) {
	userI, ok := c.Get("user")
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "No autenticado"})
		return
	}
	user := userI.(*models.User)
	var o models.Order
	if err := config.DB.Where("id = ? AND user_id = ?", c.Param("id"), user.ID).First(&o).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Pedido no encontrado"})
		return
	}
	if o.Status == models.OrderStatusCancelled {
		c.JSON(http.StatusBadRequest, gin.H{"error": "El pedido está cancelado"})
		return
	}
	if o.Paid {
		c.JSON(http.StatusOK, gin.H{"success": true})
		return
	}
	shopMarkPaid(&o, "Mis ventas")
	if o.Source == models.OrderSourceAgent {
		shopNotify(&o, fmt.Sprintf("✅ Confirmamos tu pago del pedido *%s* por *%s*. ¡Gracias! Te avisamos cuando esté listo. 🙌", o.TrackingCode, shopMoney(o.Total)))
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}
