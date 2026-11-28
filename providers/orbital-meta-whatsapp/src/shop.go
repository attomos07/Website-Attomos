package src

// shop.go — Tienda por botones (modo sin IA).
//
// Sale del Inventario de Attomos (GET /api/bot/shop/catalog): categorías →
// artículos → ficha con fotos, marca, colores, material y precio. Desde la
// ficha se compra directo o se agrega al carrito.
//
// Ópticas:
//   - Al elegir un armazón se ofrecen micas.
//   - Las micas necesitan receta: el cliente manda la foto de su receta o
//     se agenda el examen de la vista (sin receta no se venden micas).
//
// Pago (lo crea y revisa el servidor, POST /api/bot/shop/order):
//   - Tarjeta: link de Stripe; el servidor avisa por aquí cuando se paga.
//   - Transferencia: datos SPEI y se pide la foto del comprobante.
//   - Efectivo en tienda: apartado solo por hoy.
//
// Ids de las opciones:
//   m:shop · m:cart · m:promos
//   shc:<cat> · shl:<cat>:<pág> · shi:<id> · shpp:<pág>
//   shcol:<id>:<color>:<modo> · shbuy:<id> · shadd:<id> · shb:<id>
//   shmic:y|n:<modo> · shmi:<id>:<modo> · shmp:<pág>:<modo> · shrx:have|exam|none
//   shpay · shrm · shrmi:<i> · shclr · shm:card|transfer|cash
// (modo = buy | add)

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ── Catálogo ───────────────────────────────────────────────────────

type shopItem struct {
	ID            int64    `json:"id"`
	Title         string   `json:"title"`
	Description   string   `json:"description"`
	Marca         string   `json:"marca"`
	Clave         string   `json:"clave"`
	Depto         string   `json:"depto"`
	Categoria     string   `json:"categoria"`
	Kind          string   `json:"kind"`
	Service       bool     `json:"service"`
	Price         float64  `json:"price"`
	OriginalPrice float64  `json:"originalPrice"`
	PromoEnd      string   `json:"promoEnd"`
	Stock         int      `json:"stock"`
	Available     bool     `json:"available"`
	TipoArmazon   string   `json:"tipoArmazon"`
	Colors        []string `json:"colors"`
	MicaTipo      string   `json:"micaTipo"`
	Materials     []string `json:"materials"`
	Tag           string   `json:"tag"`
	Images        []string `json:"images"`
}

type shopCategory struct {
	Name  string
	Kind  string
	Items []shopItem
}

type shopCatalog struct {
	Items    []shopItem `json:"items"`
	Payments struct {
		Card     bool `json:"card"`
		Transfer bool `json:"transfer"`
		Cash     bool `json:"cash"`
	} `json:"payments"`
	cats []shopCategory
	byID map[int64]shopItem
}

var shopCache struct {
	mu   sync.Mutex
	data *shopCatalog
	at   time.Time
}

const shopCacheTTL = 2 * time.Minute

func shopAPI(method, path string, body interface{}, out interface{}) (int, error) {
	base := strings.TrimRight(os.Getenv("ATTOMOS_API_URL"), "/")
	tok := os.Getenv("BOT_API_TOKEN")
	if base == "" || tok == "" {
		return 0, fmt.Errorf("ATTOMOS_API_URL o BOT_API_TOKEN no configurados")
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, base+path, rd)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := (&http.Client{Timeout: 25 * time.Second}).Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if out != nil {
		_ = json.Unmarshal(raw, out)
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		if e.Error == "" {
			e.Error = truncateString(string(raw), 200)
		}
		return resp.StatusCode, fmt.Errorf("%s", e.Error)
	}
	return resp.StatusCode, nil
}

var shopKindOrder = map[string]int{"servicio": 0, "armazon": 1, "mica": 2, "contacto": 3, "accesorio": 4}

var shopKindLabel = map[string]string{
	"servicio": "🩺 Servicios", "armazon": "🕶️ Armazones", "mica": "🔍 Micas",
	"contacto": "👁️ Lentes de contacto", "accesorio": "🧴 Accesorios",
}

var shopKindEmoji = map[string]string{"servicio": "🩺", "armazon": "🕶️", "mica": "🔍", "contacto": "👁️", "accesorio": "🧴"}

// shopLoad — catálogo (con caché de 2 min; force = pedirlo de nuevo).
func shopLoad(force bool) (*shopCatalog, error) {
	shopCache.mu.Lock()
	defer shopCache.mu.Unlock()
	if !force && shopCache.data != nil && time.Since(shopCache.at) < shopCacheTTL {
		return shopCache.data, nil
	}
	var cat shopCatalog
	if _, err := shopAPI("GET", "/api/bot/shop/catalog?agentId="+os.Getenv("AGENT_ID"), nil, &cat); err != nil {
		if shopCache.data != nil {
			log.Printf("⚠️  [Tienda] catálogo: %v (uso el anterior)", err)
			return shopCache.data, nil
		}
		return nil, err
	}
	// Categorías: la categoría del Inventario (ya no se usan departamentos);
	// si no tiene, el tipo.
	idx := map[string]int{}
	cat.byID = map[int64]shopItem{}
	for _, it := range cat.Items {
		cat.byID[it.ID] = it
		name := strings.TrimSpace(it.Categoria)
		if name == "" {
			name = strings.TrimPrefix(strings.TrimPrefix(shopKindLabel[it.Kind], shopKindEmoji[it.Kind]), " ")
		}
		key := strings.ToLower(name)
		i, ok := idx[key]
		if !ok {
			i = len(cat.cats)
			idx[key] = i
			cat.cats = append(cat.cats, shopCategory{Name: name, Kind: it.Kind})
		}
		cat.cats[i].Items = append(cat.cats[i].Items, it)
	}
	sort.SliceStable(cat.cats, func(a, b int) bool {
		return shopKindOrder[cat.cats[a].Kind] < shopKindOrder[cat.cats[b].Kind]
	})
	shopCache.data, shopCache.at = &cat, time.Now()
	return &cat, nil
}

// shopAvailable — ¿hay catálogo del Inventario para vender?
func shopAvailable() bool {
	cat, err := shopLoad(false)
	return err == nil && len(cat.Items) > 0
}

func shopPromos(cat *shopCatalog) []shopItem {
	var out []shopItem
	for _, it := range cat.Items {
		if it.OriginalPrice > 0 && it.Available {
			out = append(out, it)
		}
	}
	return out
}

func shopHasPromos() bool {
	cat, err := shopLoad(false)
	return err == nil && len(shopPromos(cat)) > 0
}

// ── Carrito ────────────────────────────────────────────────────────

type cartLine struct {
	ItemID int64
	Title  string
	Kind   string
	Price  float64
	Qty    int
	Note   string
}

func cartTotal(lines []cartLine) float64 {
	t := 0.0
	for _, l := range lines {
		t += l.Price * float64(l.Qty)
	}
	return t
}

func cartCount(lines []cartLine) int {
	n := 0
	for _, l := range lines {
		n += l.Qty
	}
	return n
}

func cartText(lines []cartLine) string {
	var b strings.Builder
	for i, l := range lines {
		b.WriteString(fmt.Sprintf("%d. %s", i+1, l.Title))
		if l.Qty > 1 {
			b.WriteString(fmt.Sprintf(" ×%d", l.Qty))
		}
		b.WriteString(" — ")
		b.WriteString(menuPrice(l.Price * float64(l.Qty)))
		if n := shopNoteShort(l.Note); n != "" {
			b.WriteString("\n   ")
			b.WriteString(n)
		}
		b.WriteString("\n")
	}
	b.WriteString(fmt.Sprintf("\n*Total: %s*", menuPrice(cartTotal(lines))))
	return b.String()
}

// shopNoteShort — la nota sin links (la receta va como link para el negocio).
func shopNoteShort(n string) string {
	parts := []string{}
	for _, p := range strings.Split(n, " · ") {
		if strings.Contains(p, "http") {
			if strings.HasPrefix(p, "Receta") {
				parts = append(parts, "Receta enviada ✅")
			}
			continue
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, " · ")
}

func cartAdd(st *menuState, lines ...cartLine) {
	for _, l := range lines {
		merged := false
		for i := range st.Cart {
			if st.Cart[i].ItemID == l.ItemID && st.Cart[i].Note == l.Note {
				st.Cart[i].Qty += l.Qty
				merged = true
				break
			}
		}
		if !merged {
			st.Cart = append(st.Cart, l)
		}
	}
}

func lineFor(it shopItem, note string) cartLine {
	return cartLine{ItemID: it.ID, Title: it.Title, Kind: it.Kind, Price: it.Price, Qty: 1, Note: note}
}

// ── Pantallas ──────────────────────────────────────────────────────

func shopUnavailable(o menuOut) {
	o.buttons("😕 Ahorita no pude cargar el catálogo. Intenta en un momento o pide hablar con alguien.",
		btnMenu, MenuButton{ID: "m:human", Title: "Hablar con alguien"})
}

// shopCategories — primer paso: ¿qué quieres ver?
func shopCategories(o menuOut, st *menuState) {
	cat, err := shopLoad(false)
	if err != nil || len(cat.Items) == 0 {
		if err != nil {
			log.Printf("⚠️  [Tienda] %v", err)
		}
		if len(menuServices()) > 0 {
			o.buttons(menuServicesText(), btnBook, btnMenu)
			return
		}
		shopUnavailable(o)
		return
	}
	if len(cat.cats) == 1 {
		shopItemList(o, st, 0, 0)
		return
	}
	rows := []MenuRow{}
	for i, c := range cat.cats {
		if len(rows) == 9 && len(cat.cats) > 10 {
			break
		}
		label := c.Name
		if e := shopKindEmoji[c.Kind]; e != "" {
			label = e + " " + c.Name
		}
		desc := fmt.Sprintf("%d opciones", len(c.Items))
		if len(c.Items) == 1 {
			desc = "1 opción"
		}
		if from := shopMinPrice(c.Items); from > 0 {
			desc += " · desde " + menuPrice(from)
		}
		rows = append(rows, MenuRow{ID: "shc:" + strconv.Itoa(i), Title: label, Description: desc})
	}
	if len(st.Cart) > 0 && len(rows) < 10 {
		rows = append(rows, MenuRow{ID: "m:cart", Title: "🛒 Mi carrito", Description: fmt.Sprintf("%d artículo(s) · %s", cartCount(st.Cart), menuPrice(cartTotal(st.Cart)))})
	}
	o.list("🛍️ Productos y precios", "¿Qué quieres ver?", "Ver categorías", rows)
}

func shopMinPrice(items []shopItem) float64 {
	min := 0.0
	for _, it := range items {
		if it.Price > 0 && (min == 0 || it.Price < min) {
			min = it.Price
		}
	}
	return min
}

// shopRowDesc — "$1,890 · Guess · Negro" / "Agotado".
func shopRowDesc(it shopItem) string {
	parts := []string{}
	if p := menuPrice(it.Price); p != "" {
		if it.OriginalPrice > 0 {
			p += " (antes " + menuPrice(it.OriginalPrice) + ")"
		}
		parts = append(parts, p)
	}
	if it.Marca != "" && !strings.Contains(strings.ToLower(it.Title), strings.ToLower(it.Marca)) {
		parts = append(parts, it.Marca)
	}
	if len(it.Colors) == 1 {
		parts = append(parts, it.Colors[0])
	} else if len(it.Colors) > 1 {
		parts = append(parts, fmt.Sprintf("%d colores", len(it.Colors)))
	}
	if !it.Available {
		parts = append(parts, "Agotado")
	}
	return strings.Join(parts, " · ")
}

func shopItemList(o menuOut, st *menuState, ci, page int) {
	cat, err := shopLoad(false)
	if err != nil {
		shopUnavailable(o)
		return
	}
	if ci < 0 || ci >= len(cat.cats) {
		shopCategories(o, st)
		return
	}
	c := cat.cats[ci]
	st.ShopCat = ci
	rows := menuPage(c.Items, page, func(_ int, it shopItem) MenuRow {
		return MenuRow{ID: "shi:" + strconv.FormatInt(it.ID, 10), Title: it.Title, Description: shopRowDesc(it)}
	}, func(n int) string { return "shl:" + strconv.Itoa(ci) + ":" + strconv.Itoa(n) })
	label := c.Name
	if e := shopKindEmoji[c.Kind]; e != "" {
		label = e + " " + c.Name
	}
	o.list(label, "Elige uno para ver fotos, detalles y precio.", "Ver opciones", rows)
}

func shopPromoList(o menuOut, _ *menuState, page int) {
	cat, err := shopLoad(false)
	if err != nil {
		shopUnavailable(o)
		return
	}
	promos := shopPromos(cat)
	if len(promos) == 0 {
		o.buttons("Por ahora no tenemos promociones activas. ¡Pero puedes ver todo el catálogo! 🛍️", MenuButton{ID: "m:shop", Title: "🛍️ Ver productos"}, btnMenu)
		return
	}
	rows := menuPage(promos, page, func(_ int, it shopItem) MenuRow {
		return MenuRow{ID: "shi:" + strconv.FormatInt(it.ID, 10), Title: it.Title, Description: shopRowDesc(it)}
	}, func(n int) string { return "shpp:" + strconv.Itoa(n) })
	o.list("🎁 Promociones", "Estas son las promociones vigentes:", "Ver promociones", rows)
}

func shopCard(it shopItem) string {
	var b strings.Builder
	e := shopKindEmoji[it.Kind]
	if e == "" {
		e = "🛍️"
	}
	b.WriteString(e)
	b.WriteString(" *")
	b.WriteString(it.Title)
	b.WriteString("*")
	if it.Tag != "" {
		b.WriteString("  ·  ")
		b.WriteString(it.Tag)
	}
	b.WriteString("\n")
	if it.Marca != "" {
		b.WriteString("\nMarca: ")
		b.WriteString(it.Marca)
	}
	if it.TipoArmazon != "" {
		b.WriteString("\nTipo: ")
		b.WriteString(it.TipoArmazon)
	}
	if len(it.Colors) > 0 {
		label := "Color"
		if len(it.Colors) > 1 {
			label = "Colores"
		}
		b.WriteString("\n")
		b.WriteString(label)
		b.WriteString(": ")
		b.WriteString(strings.Join(it.Colors, ", "))
	}
	if len(it.Materials) > 0 {
		b.WriteString("\nMaterial: ")
		b.WriteString(strings.Join(it.Materials, ", "))
	}
	if m := map[string]string{"oftalmico": "Oftálmica", "sol": "De sol"}[it.MicaTipo]; m != "" {
		b.WriteString("\nMica: ")
		b.WriteString(m)
	}
	if it.Clave != "" && !it.Service {
		b.WriteString("\nModelo/clave: ")
		b.WriteString(it.Clave)
	}
	b.WriteString("\n\n*Precio: ")
	b.WriteString(menuPrice(it.Price))
	b.WriteString("*")
	if it.OriginalPrice > 0 {
		b.WriteString(" ~")
		b.WriteString(menuPrice(it.OriginalPrice))
		b.WriteString("~")
		if it.PromoEnd != "" {
			if t, err := time.Parse("2006-01-02", it.PromoEnd); err == nil {
				b.WriteString(fmt.Sprintf("\n🎁 Promoción hasta el %d/%02d", t.Day(), int(t.Month())))
			}
		}
	}
	if !it.Service {
		switch {
		case !it.Available:
			b.WriteString("\n❌ Agotado por ahora")
		case it.Stock <= 3:
			b.WriteString(fmt.Sprintf("\n✅ Disponible (quedan %d)", it.Stock))
		default:
			b.WriteString("\n✅ Disponible")
		}
	}
	if d := strings.TrimSpace(it.Description); d != "" {
		b.WriteString("\n\n")
		b.WriteString(clip(d, 500))
	}
	return b.String()
}

func shopShowItem(o menuOut, st *menuState, id int64) {
	cat, err := shopLoad(false)
	if err != nil {
		shopUnavailable(o)
		return
	}
	it, ok := cat.byID[id]
	if !ok {
		if cat, err = shopLoad(true); err == nil {
			it, ok = cat.byID[id]
		}
	}
	if !ok {
		o.text("😕 Ese artículo ya no está disponible.")
		shopCategories(o, st)
		return
	}
	back := MenuButton{ID: "m:shop", Title: "⬅️ Ver otros"}
	for i, c := range cat.cats {
		for _, x := range c.Items {
			if x.ID == it.ID {
				back.ID = "shc:" + strconv.Itoa(i)
			}
		}
	}
	card := shopCard(it)
	body := "¿Qué te gustaría hacer?"
	if len(it.Images) == 0 {
		body = card
	} else {
		for i, img := range it.Images {
			if i >= 3 {
				break
			}
			caption := ""
			if i == 0 {
				caption = clip(card, 1024)
			}
			if err := o.c.SendImage(o.phone, img, caption); err != nil {
				log.Printf("⚠️  [Tienda] foto de %d: %v", it.ID, err)
				if i == 0 {
					body = card
				}
				break
			}
		}
		NotifyCRM("out", o.phone, o.name, card, "bot")
	}
	ids := strconv.FormatInt(it.ID, 10)
	switch {
	case it.Service:
		o.buttons(body, MenuButton{ID: "shb:" + ids, Title: "📅 Agendar"}, back, btnMenu)
	case !it.Available:
		o.buttons(body, back, MenuButton{ID: "m:human", Title: "👤 Preguntar"}, btnMenu)
	default:
		o.buttons(body, MenuButton{ID: "shbuy:" + ids, Title: "🛒 Comprar ahora"}, MenuButton{ID: "shadd:" + ids, Title: "➕ Al carrito"}, back)
	}
}

// shopPick — tocó Comprar o Al carrito (mode = buy | add).
func shopPick(o menuOut, st *menuState, id int64, mode string) {
	cat, err := shopLoad(false)
	if err != nil {
		shopUnavailable(o)
		return
	}
	it, ok := cat.byID[id]
	if !ok || !it.Available || it.Service {
		shopShowItem(o, st, id)
		return
	}
	if len(it.Colors) > 1 {
		rows := []MenuRow{}
		for i, c := range it.Colors {
			if i >= 10 {
				break
			}
			rows = append(rows, MenuRow{ID: fmt.Sprintf("shcol:%d:%d:%s", id, i, mode), Title: c})
		}
		o.list("🎨 Color", "*"+it.Title+"*\n\n¿En qué color lo quieres?", "Ver colores", rows)
		return
	}
	note := ""
	if len(it.Colors) == 1 {
		note = "Color: " + it.Colors[0]
	}
	shopAfterPick(o, st, it, note, mode)
}

func shopAfterPick(o menuOut, st *menuState, it shopItem, note, mode string) {
	line := lineFor(it, note)
	switch it.Kind {
	case "armazon":
		if len(shopMicas()) > 0 {
			st.FrameLine = &line
			st.MicaLine = nil
			st.ShopMode = mode
			o.buttons("👓 ¿Le agregamos micas a tu armazón?\n\nSi eliges micas te voy a pedir tu receta (o agendamos tu examen de la vista).",
				MenuButton{ID: "shmic:y:" + mode, Title: "👓 Sí, con micas"},
				MenuButton{ID: "shmic:n:" + mode, Title: "Solo el armazón"})
			return
		}
	case "mica":
		st.FrameLine = nil
		st.MicaLine = &line
		st.ShopMode = mode
		shopAskRx(o, st)
		return
	}
	shopCommit(o, st, mode, line)
}

func shopMicas() []shopItem {
	cat, err := shopLoad(false)
	if err != nil {
		return nil
	}
	var out []shopItem
	for _, it := range cat.Items {
		if it.Kind == "mica" && it.Available {
			out = append(out, it)
		}
	}
	return out
}

func shopMicaList(o menuOut, st *menuState, page int, mode string) {
	micas := shopMicas()
	if len(micas) == 0 {
		shopCommitFrame(o, st)
		return
	}
	rows := menuPage(micas, page, func(_ int, it shopItem) MenuRow {
		return MenuRow{ID: fmt.Sprintf("shmi:%d:%s", it.ID, mode), Title: it.Title, Description: shopRowDesc(it)}
	}, func(n int) string { return fmt.Sprintf("shmp:%d:%s", n, mode) })
	o.list("🔍 Micas", "¿Qué micas quieres?", "Ver micas", rows)
}

func shopAskRx(o menuOut, st *menuState) {
	what := "las micas"
	if st.MicaLine != nil {
		what = "*" + st.MicaLine.Title + "*"
	}
	o.buttons("📋 Para "+what+" necesitamos tu graduación.\n\n¿Tienes tu receta? Si no, agendamos tu examen de la vista.",
		MenuButton{ID: "shrx:have", Title: "📸 Tengo receta"},
		MenuButton{ID: "shrx:exam", Title: "📅 Agendar examen"},
		MenuButton{ID: "shrx:none", Title: "Sin micas"})
}

// shopCommitFrame — solo el armazón (sin micas).
func shopCommitFrame(o menuOut, st *menuState) {
	lines := []cartLine{}
	if st.FrameLine != nil {
		lines = append(lines, *st.FrameLine)
	}
	mode := st.ShopMode
	st.FrameLine, st.MicaLine = nil, nil
	if len(lines) == 0 {
		shopCategories(o, st)
		return
	}
	shopCommit(o, st, mode, lines...)
}

// shopCommit — agrega al carrito (add) o pasa a pagar solo eso (buy).
func shopCommit(o menuOut, st *menuState, mode string, lines ...cartLine) {
	st.FrameLine, st.MicaLine, st.ShopMode = nil, nil, ""
	if mode == "buy" {
		st.Checkout = lines
		st.CheckoutFromCart = false
		shopSummary(o, st)
		return
	}
	cartAdd(st, lines...)
	o.buttons(fmt.Sprintf("✅ Agregado a tu carrito.\n\n🛒 Llevas %d artículo(s) · *%s*", cartCount(st.Cart), menuPrice(cartTotal(st.Cart))),
		MenuButton{ID: "shpay", Title: "🧾 Pagar"},
		MenuButton{ID: "m:shop", Title: "🛍️ Seguir viendo"},
		MenuButton{ID: "m:cart", Title: "🛒 Ver carrito"})
}

func shopShowCart(o menuOut, st *menuState) {
	if len(st.Cart) == 0 {
		o.buttons("🛒 Tu carrito está vacío.", MenuButton{ID: "m:shop", Title: "🛍️ Ver productos"}, btnMenu)
		return
	}
	o.buttons("🛒 *Tu carrito*\n\n"+cartText(st.Cart),
		MenuButton{ID: "shpay", Title: "🧾 Pagar"},
		MenuButton{ID: "shrm", Title: "✏️ Quitar algo"},
		MenuButton{ID: "m:shop", Title: "🛍️ Seguir viendo"})
}

func shopRemoveList(o menuOut, st *menuState) {
	if len(st.Cart) == 0 {
		shopShowCart(o, st)
		return
	}
	rows := []MenuRow{}
	for i, l := range st.Cart {
		if i >= 9 {
			break
		}
		desc := menuPrice(l.Price * float64(l.Qty))
		if l.Qty > 1 {
			desc = fmt.Sprintf("×%d · %s (quita 1)", l.Qty, desc)
		}
		rows = append(rows, MenuRow{ID: "shrmi:" + strconv.Itoa(i), Title: l.Title, Description: desc})
	}
	rows = append(rows, MenuRow{ID: "shclr", Title: "🗑️ Vaciar carrito"})
	o.list("✏️ Quitar del carrito", "¿Qué quito?", "Ver artículos", rows)
}

func shopSummary(o menuOut, st *menuState) {
	if len(st.Checkout) == 0 {
		shopShowCart(o, st)
		return
	}
	cat, err := shopLoad(false)
	if err != nil {
		shopUnavailable(o)
		return
	}
	btns := []MenuButton{}
	if cat.Payments.Card {
		btns = append(btns, MenuButton{ID: "shm:card", Title: "💳 Tarjeta"})
	}
	if cat.Payments.Transfer {
		btns = append(btns, MenuButton{ID: "shm:transfer", Title: "🏦 Transferencia"})
	}
	btns = append(btns, MenuButton{ID: "shm:cash", Title: "🏪 Pagar en tienda"})
	o.buttons("🧾 *Tu pedido*\n\n"+cartText(st.Checkout)+"\n\n¿Cómo quieres pagar?", btns...)
}

// shopPlaceOrder — elige forma de pago → se crea el pedido en Attomos.
func shopPlaceOrder(o menuOut, st *menuState, method string) {
	if len(st.Checkout) == 0 {
		shopShowCart(o, st)
		return
	}
	type line struct {
		ItemID int64  `json:"itemId"`
		Qty    int    `json:"qty"`
		Note   string `json:"note"`
	}
	agentID, _ := strconv.Atoi(os.Getenv("AGENT_ID"))
	req := map[string]interface{}{"agentId": agentID, "phone": o.phone, "name": o.name, "method": method}
	items := []line{}
	for _, l := range st.Checkout {
		items = append(items, line{ItemID: l.ItemID, Qty: l.Qty, Note: l.Note})
	}
	req["items"] = items
	var out struct {
		OrderID      uint    `json:"orderId"`
		TrackingCode string  `json:"trackingCode"`
		Total        float64 `json:"total"`
		CheckoutURL  string  `json:"checkoutUrl"`
		Clabe        string  `json:"clabe"`
		Bank         string  `json:"bank"`
		AccountName  string  `json:"accountName"`
	}
	code, err := shopAPI("POST", "/api/bot/shop/order", req, &out)
	if err != nil {
		log.Printf("❌ [Tienda] pedido de %s: %v", o.phone, err)
		if code == http.StatusConflict {
			shopLoad(true)
			o.buttons("😕 "+err.Error()+"\n\nRevisa tu pedido y vuelve a intentarlo.", MenuButton{ID: "m:cart", Title: "🛒 Ver carrito"}, MenuButton{ID: "m:shop", Title: "🛍️ Ver productos"})
			return
		}
		o.buttons("😕 No pude registrar tu pedido ahorita. "+err.Error(), MenuButton{ID: "shpay2", Title: "Reintentar"}, MenuButton{ID: "m:human", Title: "Hablar con alguien"})
		return
	}
	if st.CheckoutFromCart {
		st.Cart = nil
	}
	st.Checkout, st.CheckoutFromCart = nil, false
	shopLoad(true) // la existencia cambió

	total := menuPrice(out.Total)
	switch method {
	case "card":
		o.text(fmt.Sprintf("💳 *Paga con tarjeta aquí:*\n%s\n\nPedido *%s* · Total *%s*\nEl link vale 23 horas. En cuanto se confirme el pago te aviso por aquí ✅", out.CheckoutURL, out.TrackingCode, total))
	case "transfer":
		var b strings.Builder
		b.WriteString(fmt.Sprintf("🏦 *Datos para transferir*\n\nMonto: *%s*\nCLABE: *%s*", total, out.Clabe))
		if out.Bank != "" {
			b.WriteString("\nBanco: ")
			b.WriteString(out.Bank)
		}
		if out.AccountName != "" {
			b.WriteString("\nA nombre de: ")
			b.WriteString(out.AccountName)
		}
		b.WriteString(fmt.Sprintf("\nConcepto: %s\n\nCuando transfieras, *mándame aquí la foto del comprobante* 📸 y te confirmamos.", out.TrackingCode))
		st.Step, st.OrderID = "receipt_photo", out.OrderID
		o.text(b.String())
	default:
		until := shopCloseToday()
		msg := fmt.Sprintf("🏪 *¡Listo, te lo apartamos!*\n\nPedido *%s* · Total *%s*\nPásalo a pagar *hoy*", out.TrackingCode, total)
		if until != "" {
			msg += " antes de las " + until
		}
		msg += ". Si no pasas hoy, el apartado se libera.\n\n" + menuLocationText()
		o.buttons(clip(msg, 1024), btnMenu)
	}
}

// shopCloseToday — hora de cierre de hoy ("7:00 p.m."), "" si no se sabe.
func shopCloseToday() string {
	cfg := GetBusinessConfig()
	if cfg == nil {
		return ""
	}
	loc := time.Local
	if cfg.Schedule.Timezone != "" {
		if l, err := time.LoadLocation(cfg.Schedule.Timezone); err == nil {
			loc = l
		}
	}
	wd := int(time.Now().In(loc).Weekday()) // 0 = domingo
	idx := (wd + 6) % 7                     // menuWeek empieza en lunes
	ds := menuWeek[idx].get(&cfg.Schedule)
	if ds == nil || ds.Close == "" {
		return ""
	}
	return bookingHora12(ds.Close)
}

// shopExamService — el servicio de examen de la vista ("" si no hay).
func shopExamService() string {
	if cat, err := shopLoad(false); err == nil {
		for _, it := range cat.Items {
			if it.Service && strings.Contains(strings.ToLower(NormalizeText(it.Title)), "examen") {
				return it.Title
			}
		}
	}
	for _, s := range menuServices() {
		if strings.Contains(strings.ToLower(NormalizeText(s.Title)), "examen") {
			return s.Title
		}
	}
	return ""
}

// ── Entrada desde menu.go ──────────────────────────────────────────

// shopHandle — opciones de la tienda. Regresa false si el id no es suyo.
func shopHandle(o menuOut, st *menuState, key, arg string) bool {
	parts := strings.Split(arg, ":")
	num := func(i int) int64 {
		if i >= len(parts) {
			return 0
		}
		n, _ := strconv.ParseInt(parts[i], 10, 64)
		return n
	}
	str := func(i int) string {
		if i >= len(parts) {
			return ""
		}
		return parts[i]
	}
	switch key {
	case "shc":
		shopItemList(o, st, int(num(0)), 0)
	case "shl":
		shopItemList(o, st, int(num(0)), int(num(1)))
	case "shpp":
		shopPromoList(o, st, int(num(0)))
	case "shi":
		shopShowItem(o, st, num(0))
	case "shbuy":
		shopPick(o, st, num(0), "buy")
	case "shadd":
		shopPick(o, st, num(0), "add")
	case "shcol":
		cat, err := shopLoad(false)
		if err != nil {
			shopUnavailable(o)
			return true
		}
		it, ok := cat.byID[num(0)]
		ci := int(num(1))
		if !ok || ci < 0 || ci >= len(it.Colors) {
			shopShowItem(o, st, num(0))
			return true
		}
		shopAfterPick(o, st, it, "Color: "+it.Colors[ci], str(2))
	case "shb":
		cat, err := shopLoad(false)
		if err == nil {
			if it, ok := cat.byID[num(0)]; ok {
				st.Step, st.Date, st.Time = "", "", ""
				st.Service = it.Title
				menuDayList(o, st)
				return true
			}
		}
		menuOption(o, st, "book")
	case "shmic":
		if st.FrameLine == nil {
			shopCategories(o, st)
			return true
		}
		if str(0) == "y" {
			shopMicaList(o, st, 0, str(1))
		} else {
			shopCommitFrame(o, st)
		}
	case "shmp":
		shopMicaList(o, st, int(num(0)), str(1))
	case "shmi":
		cat, err := shopLoad(false)
		if err != nil {
			shopUnavailable(o)
			return true
		}
		it, ok := cat.byID[num(0)]
		if !ok || !it.Available {
			shopMicaList(o, st, 0, str(1))
			return true
		}
		l := lineFor(it, "")
		if st.FrameLine != nil {
			l.Note = "Para: " + st.FrameLine.Title
		}
		st.MicaLine = &l
		st.ShopMode = str(1)
		shopAskRx(o, st)
	case "shrx":
		switch str(0) {
		case "have":
			st.Step = "rx_photo"
			o.text("📸 Mándame una *foto clara de tu receta* (la graduación). Puede ser foto o PDF.")
		case "exam":
			// Sin receta no se venden micas: el armazón se queda en el
			// carrito y se agenda el examen.
			if st.FrameLine != nil {
				cartAdd(st, *st.FrameLine)
			}
			hadFrame := st.FrameLine != nil
			st.FrameLine, st.MicaLine, st.ShopMode = nil, nil, ""
			msg := "👓 Para las micas primero necesitamos tu examen de la vista. ¡Te lo agendo!"
			if hadFrame {
				msg += "\n\n🛒 Dejé tu armazón en el carrito; después del examen lo pagas desde *Mi carrito*."
			}
			o.text(msg)
			st.Step, st.Date, st.Time = "", "", ""
			st.Service = shopExamService()
			if st.Service == "" && len(menuBookServices()) > 0 {
				menuServiceList(o, 0)
				return true
			}
			menuDayList(o, st)
		default:
			if st.FrameLine != nil {
				shopCommitFrame(o, st)
			} else {
				st.MicaLine, st.ShopMode = nil, ""
				shopCategories(o, st)
			}
		}
	case "shpay":
		st.Checkout = append([]cartLine(nil), st.Cart...)
		st.CheckoutFromCart = true
		shopSummary(o, st)
	case "shpay2":
		shopSummary(o, st)
	case "shrm":
		shopRemoveList(o, st)
	case "shrmi":
		i := int(num(0))
		if i >= 0 && i < len(st.Cart) {
			if st.Cart[i].Qty > 1 {
				st.Cart[i].Qty--
			} else {
				st.Cart = append(st.Cart[:i], st.Cart[i+1:]...)
			}
		}
		shopShowCart(o, st)
	case "shclr":
		st.Cart = nil
		o.buttons("🗑️ Listo, vacié tu carrito.", MenuButton{ID: "m:shop", Title: "🛍️ Ver productos"}, btnMenu)
	case "shm":
		shopPlaceOrder(o, st, str(0))
	default:
		return false
	}
	return true
}

// ── Fotos (receta y comprobante) ───────────────────────────────────

func shopUpload(data []byte, mime, kind string, orderID uint, phone string) (string, error) {
	base := strings.TrimRight(os.Getenv("ATTOMOS_API_URL"), "/")
	tok := os.Getenv("BOT_API_TOKEN")
	if base == "" || tok == "" {
		return "", fmt.Errorf("ATTOMOS_API_URL o BOT_API_TOKEN no configurados")
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.WriteField("agentId", os.Getenv("AGENT_ID"))
	_ = w.WriteField("phone", phone)
	_ = w.WriteField("kind", kind)
	if orderID > 0 {
		_ = w.WriteField("orderId", strconv.Itoa(int(orderID)))
	}
	ext := map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp", "application/pdf": ".pdf"}[mime]
	if ext == "" {
		ext = ".jpg"
		mime = "image/jpeg"
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s%s"`, kind, ext))
	h.Set("Content-Type", mime)
	part, err := w.CreatePart(h)
	if err != nil {
		return "", err
	}
	if _, err := part.Write(data); err != nil {
		return "", err
	}
	w.Close()
	req, err := http.NewRequest("POST", base+"/api/bot/shop/attachment", &buf)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", w.FormDataContentType())
	resp, err := (&http.Client{Timeout: 60 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		URL   string `json:"url"`
		Error string `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode != http.StatusOK || out.URL == "" {
		if out.Error == "" {
			out.Error = fmt.Sprintf("status %d", resp.StatusCode)
		}
		return "", fmt.Errorf("%s", out.Error)
	}
	return out.URL, nil
}

// HandleMenuMedia — el cliente mandó una foto o PDF en modo con botones.
func HandleMenuMedia(c *MetaClient, phone, name string, media MetaInboundMedia) {
	o := menuOut{c: c, phone: phone, name: name}
	st := getMenuState(phone)
	log.Printf("📎 [Menú] %s mandó un archivo (%s) paso=%q", phone, media.MimeType, st.Step)

	switch st.Step {
	case "rx_photo", "receipt_photo":
	default:
		o.buttons("📎 ¡Gracias! Recibí tu archivo. Si es para un pedido, se lo paso al equipo.\n\n¿Te ayudo con algo más?", btnMenu, MenuButton{ID: "m:human", Title: "Hablar con alguien"})
		return
	}

	data, mime, err := c.DownloadMedia(media.ID)
	if err != nil {
		log.Printf("❌ [Menú] descargar archivo de %s: %v", phone, err)
		o.text("😕 No pude abrir tu archivo. ¿Me lo mandas de nuevo, por favor? (foto o PDF de menos de 8 MB)")
		return
	}
	if mime == "" {
		mime = media.MimeType
	}

	if st.Step == "receipt_photo" {
		orderID := st.OrderID
		if _, err := shopUpload(data, mime, "comprobante", orderID, phone); err != nil {
			log.Printf("❌ [Menú] comprobante de %s: %v", phone, err)
			o.text("😕 No pude guardar tu comprobante. ¿Me lo mandas de nuevo?")
			return
		}
		st.Step, st.OrderID = "", 0
		o.buttons("✅ ¡Recibimos tu comprobante! Lo revisamos y te confirmamos por aquí en cuanto se refleje el pago.", btnMenu)
		return
	}

	// Receta para las micas.
	link, err := shopUpload(data, mime, "receta", 0, phone)
	if err != nil {
		log.Printf("❌ [Menú] receta de %s: %v", phone, err)
		o.text("😕 No pude guardar tu receta. ¿Me la mandas de nuevo?")
		return
	}
	st.Step = ""
	if st.MicaLine == nil {
		o.buttons("✅ Recibí tu receta.", MenuButton{ID: "m:shop", Title: "🛍️ Ver productos"}, btnMenu)
		return
	}
	mica := *st.MicaLine
	if mica.Note != "" {
		mica.Note += " · "
	}
	mica.Note += "Receta: " + link
	lines := []cartLine{}
	if st.FrameLine != nil {
		lines = append(lines, *st.FrameLine)
	}
	lines = append(lines, mica)
	mode := st.ShopMode
	o.text("✅ Recibí tu receta. Nuestro optometrista la revisa antes de mandar a hacer tus micas.")
	shopCommit(o, st, mode, lines...)
}
