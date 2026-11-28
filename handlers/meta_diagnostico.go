package handlers

// meta_diagnostico.go — ¿Por qué el bot de WhatsApp Business (OrbitalBot)
// no contesta?
//
//   GET /api/meta/diagnostico/:agent_id   (con sesión; abrir en el navegador)
//
// Revisa, en orden, cada eslabón entre el celular del cliente y el bot:
//   1. Credenciales: Meta acepta el token y el Phone Number ID.
//   2. Suscripción: la cuenta de WhatsApp (WABA) tiene suscrita la app de
//      Attomos (si no, Meta no manda NINGÚN mensaje). Con ?arreglar=1 la
//      suscribe.
//   3. Webhooks: cuándo llegó el último aviso de Meta a Attomos para este
//      agente (desde que arrancó Attomos).
//   4. Bot: el OrbitalBot responde en su servidor (/health).
//      Con ?log=1 se agregan las últimas líneas del log del bot.
// Y regresa qué hacer en cada caso que falle.
//
// Además, al guardar credenciales (SaveMetaCredentials) se suscribe la WABA
// sola (metaSubscribeWABA), para que nadie tenga que hacerlo a mano.

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"attomos/config"
	"attomos/models"

	"github.com/gin-gonic/gin"
)

/* ---------- último webhook recibido por agente (en memoria) ---------- */

var metaLastHook = struct {
	sync.RWMutex
	at map[uint]time.Time
	n  map[uint]int
}{at: map[uint]time.Time{}, n: map[uint]int{}}

// metaNoteWebhook: llegó un aviso de Meta para ese agente.
func metaNoteWebhook(agentID uint) {
	metaLastHook.Lock()
	metaLastHook.at[agentID] = time.Now()
	metaLastHook.n[agentID]++
	metaLastHook.Unlock()
}

/* ---------- suscripción de la WABA a la app ---------- */

// metaSubscribeWABA: POST /{waba}/subscribed_apps con el token del cliente.
func metaSubscribeWABA(accessToken, wabaID string) error {
	req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("https://graph.facebook.com/%s/%s/subscribed_apps", metaSendAPIVersion, wabaID), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("Meta respondió %d: %s", resp.StatusCode, string(b))
	}
	return nil
}

type metaSubscribedApp struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// metaListSubscribedApps: GET /{waba}/subscribed_apps.
func metaListSubscribedApps(accessToken, wabaID string) ([]metaSubscribedApp, error) {
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("https://graph.facebook.com/%s/%s/subscribed_apps", metaSendAPIVersion, wabaID), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out struct {
		Data []struct {
			WhatsAppBusinessAPIData metaSubscribedApp `json:"whatsapp_business_api_data"`
		} `json:"data"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if out.Error != nil {
		return nil, fmt.Errorf("%s", out.Error.Message)
	}
	apps := make([]metaSubscribedApp, 0, len(out.Data))
	for _, d := range out.Data {
		apps = append(apps, d.WhatsAppBusinessAPIData)
	}
	return apps, nil
}

/* ---------- diagnóstico ---------- */

type metaCheck struct {
	Paso    string `json:"paso"`
	OK      bool   `json:"ok"`
	Detalle string `json:"detalle"`
	Arreglo string `json:"arreglo,omitempty"`
}

// MetaDiagnostico — GET /api/meta/diagnostico/:agent_id[?arreglar=1]
func MetaDiagnostico(c *gin.Context) {
	userI, ok := c.Get("user")
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "No autenticado"})
		return
	}
	user := userI.(*models.User)
	id, _ := strconv.ParseUint(c.Param("agent_id"), 10, 32)
	var agent models.Agent
	if err := config.DB.Where("id = ? AND user_id = ?", id, user.ID).First(&agent).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Agente no encontrado"})
		return
	}
	if !agent.IsOrbitalBot() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Este diagnóstico es para agentes de WhatsApp Business (Meta)."})
		return
	}
	fix := c.Query("arreglar") == "1"
	var checks []metaCheck
	servidor := "" // salida del servidor del bot (solo si no responde)

	// 1. Credenciales
	if agent.MetaAccessToken == "" || agent.MetaPhoneNumberID == "" || agent.MetaWABAID == "" {
		checks = append(checks, metaCheck{Paso: "1. Credenciales", OK: false, Detalle: "Faltan el token, el Phone Number ID o el WABA ID.",
			Arreglo: "En el agente → Actualizar credenciales."})
	} else if num, name, err := fetchMetaPhoneNumberInfo(agent.MetaAccessToken, agent.MetaPhoneNumberID); err != nil {
		checks = append(checks, metaCheck{Paso: "1. Credenciales", OK: false, Detalle: "Meta rechaza el token: " + err.Error(),
			Arreglo: "El token venció o no tiene permisos. Genera uno permanente (Usuario del sistema con whatsapp_business_messaging y whatsapp_business_management) y ponlo en Actualizar credenciales."})
	} else {
		checks = append(checks, metaCheck{Paso: "1. Credenciales", OK: true, Detalle: fmt.Sprintf("Token válido · %s (%s)", num, name)})
	}
	tokenInfo := diagTokenInfo(agent.MetaAccessToken)

	// 2. Suscripción WABA ↔ app
	if agent.MetaAccessToken != "" && agent.MetaWABAID != "" {
		apps, err := metaListSubscribedApps(agent.MetaAccessToken, agent.MetaWABAID)
		appID := os.Getenv("META_APP_ID")
		has := false
		names := []string{}
		for _, a := range apps {
			names = append(names, fmt.Sprintf("%s (%s)", a.Name, a.ID))
			if a.ID == appID || appID == "" {
				has = true
			}
		}
		switch {
		case err != nil:
			checks = append(checks, metaCheck{Paso: "2. Suscripción de la WABA a la app", OK: false, Detalle: "No se pudo consultar: " + err.Error()})
		case !has && fix:
			if err := metaSubscribeWABA(agent.MetaAccessToken, agent.MetaWABAID); err != nil {
				checks = append(checks, metaCheck{Paso: "2. Suscripción de la WABA a la app", OK: false, Detalle: "No se pudo suscribir: " + err.Error()})
			} else {
				checks = append(checks, metaCheck{Paso: "2. Suscripción de la WABA a la app", OK: true, Detalle: "No estaba suscrita; se suscribió ahora ✅. Vuelve a mandar un mensaje."})
			}
		case !has:
			checks = append(checks, metaCheck{Paso: "2. Suscripción de la WABA a la app", OK: false,
				Detalle: fmt.Sprintf("La app de Attomos no está suscrita a esta WABA (suscritas: %v). Meta no manda ningún mensaje así.", names),
				Arreglo: "Abre esta misma URL con ?arreglar=1 al final."})
		default:
			checks = append(checks, metaCheck{Paso: "2. Suscripción de la WABA a la app", OK: true, Detalle: fmt.Sprintf("Suscrita: %v", names)})
		}
	}

	// 3. Webhooks recibidos
	metaLastHook.RLock()
	last, n := metaLastHook.at[agent.ID], metaLastHook.n[agent.ID]
	metaLastHook.RUnlock()
	if n == 0 {
		checks = append(checks, metaCheck{Paso: "3. Mensajes que llegan de Meta", OK: false,
			Detalle: "Desde que arrancó Attomos no ha llegado ningún aviso de Meta para este agente.",
			Arreglo: fmt.Sprintf("En Meta for Developers → tu app → WhatsApp → Configuración: URL %s/webhook/meta/%d (o la del webhook de la app, /webhook/meta-app), token %s, y suscribe el campo \"messages\". Si es el número de prueba, agrega tu celular en API Setup → \"Para\".",
				os.Getenv("BASE_URL"), agent.ID, generateWebhookVerifyToken(agent.ID))})
	} else {
		checks = append(checks, metaCheck{Paso: "3. Mensajes que llegan de Meta", OK: true,
			Detalle: fmt.Sprintf("%d aviso(s); el último hace %s.", n, time.Since(last).Round(time.Second))})
	}

	// 4. Bot en su servidor
	if agent.ServerIP == "" || agent.Port == 0 {
		checks = append(checks, metaCheck{Paso: "4. Bot", OK: false, Detalle: "El agente no tiene servidor/puerto asignado.", Arreglo: "Haz Redeploy."})
	} else {
		resp, err := (&http.Client{Timeout: 6 * time.Second}).Get(fmt.Sprintf("http://%s:%d/health", agent.ServerIP, agent.Port))
		if err != nil {
			checks = append(checks, metaCheck{Paso: "4. Bot", OK: false, Detalle: "El bot no responde desde Attomos: " + err.Error(), Arreglo: "Mira \"servidor\" abajo: si el servicio no está activo, el log dice por qué; si está activo y responde en localhost, el puerto está bloqueado por el firewall (con ?arreglar=1 se abre)."})
			// Qué pasa dentro del servidor (por SSH).
			if agent.ServerPassword != "" {
				script := fmt.Sprintf(`echo "== servicio: $(systemctl is-active orbital-bot-%[1]d)"
echo "== escuchando en :%[2]d:"; ss -ltnp 2>/dev/null | grep ':%[2]d ' || echo "(nadie)"
echo "== health local: $(curl -s -m 3 -o /dev/null -w '%%{http_code}' http://127.0.0.1:%[2]d/health || echo falla)"
echo "== firewall:"; (ufw status 2>/dev/null | head -8) || echo "(sin ufw)"
echo "== últimas líneas del log:"; tail -n 40 /var/log/orbital-bot-%[1]d.log 2>/dev/null || journalctl -u orbital-bot-%[1]d -n 40 --no-pager`, agent.ID, agent.Port)
				if fix {
					// Abrir el puerto del bot en el firewall.
					open := fmt.Sprintf("if command -v ufw >/dev/null 2>&1; then ufw allow %d/tcp; fi", agent.Port)
					if out, err := executeSSHCommand(agent.ServerIP, agent.ServerPassword, open); err == nil {
						servidor = "== arreglo: puerto abierto en el firewall → " + strings.TrimSpace(out) + "\n"
					}
				}
				if out, err := executeSSHCommand(agent.ServerIP, agent.ServerPassword, script); err == nil {
					servidor += out
				} else {
					servidor = "No se pudo entrar por SSH: " + err.Error()
				}
			}
		} else {
			resp.Body.Close()
			checks = append(checks, metaCheck{Paso: "4. Bot", OK: resp.StatusCode == http.StatusOK, Detalle: fmt.Sprintf("El bot responde (%d).", resp.StatusCode)})
		}
	}

	// 5. IA (Gemini)
	var fu models.User
	if config.DB.Preload("GoogleCloudProject").First(&fu, user.ID).Error == nil && fu.GetGeminiAPIKey() != "" {
		checks = append(checks, metaCheck{Paso: "5. IA (Gemini)", OK: true, Detalle: "El negocio tiene clave de Gemini. Si el log del bot dice \"Gemini AI: ❌\", haz Redeploy para que la tome."})
	} else if fix {
		// Generar la key (Google Cloud) y ponérsela al bot. Tarda ~1-2 min.
		key, gerr := ensureUserGeminiKey(user.ID, fu.Email)
		switch {
		case gerr != nil:
			checks = append(checks, metaCheck{Paso: "5. IA (Gemini)", OK: false, Detalle: "No se pudo generar la clave de Gemini: " + gerr.Error(),
				Arreglo: "Revisa en Railway GCP_ORGANIZATION_ID, GCP_BILLING_ACCOUNT_ID y GCP_SERVICE_ACCOUNT_JSON (la cuenta de servicio necesita crear proyectos, vincular facturación y crear API keys). Mientras, el bot contesta con el menú de botones."})
		default:
			if serr := orbitalSetGeminiKey(&agent, key); serr != nil {
				checks = append(checks, metaCheck{Paso: "5. IA (Gemini)", OK: false, Detalle: "Clave generada, pero no se pudo poner en el bot: " + serr.Error(), Arreglo: "Haz Redeploy del agente."})
			} else {
				checks = append(checks, metaCheck{Paso: "5. IA (Gemini)", OK: true, Detalle: "Clave de Gemini generada y puesta en el bot (se reinició)."})
			}
		}
	} else {
		estado := "sin proyecto"
		if fu.GoogleCloudProject != nil {
			estado = "proyecto " + fu.GoogleCloudProject.ProjectStatus
		}
		checks = append(checks, metaCheck{Paso: "5. IA (Gemini)", OK: false, Detalle: "El negocio no tiene clave de Gemini (" + estado + "): el bot contesta con el menú de botones, sin IA.",
			Arreglo: "Abre esta URL con ?arreglar=1 para generarla automáticamente (tarda 1-2 min)."})
	}

	todo := true
	for _, ch := range checks {
		if !ch.OK {
			todo = false
		}
	}
	out := gin.H{"agente": agent.ID, "todoBien": todo, "revisiones": checks}
	// ?log=1 → últimas líneas del log del bot aunque responda bien.
	if c.Query("log") == "1" && servidor == "" && agent.ServerIP != "" && agent.ServerPassword != "" {
		script := fmt.Sprintf(`echo "== servicio: $(systemctl is-active orbital-bot-%[1]d)"
echo "== AGENT_ID en el servidor: $(grep -h '^AGENT_ID=' /opt/orbital-bot-%[1]d/.env /root/orbital-bot-%[1]d/.env 2>/dev/null | head -1)"
echo "== últimas líneas del log:"; tail -n 120 /var/log/orbital-bot-%[1]d.log 2>/dev/null || journalctl -u orbital-bot-%[1]d -n 120 --no-pager`, agent.ID)
		if o, err := executeSSHCommand(agent.ServerIP, agent.ServerPassword, script); err == nil {
			servidor = o
		} else {
			servidor = "No se pudo entrar por SSH: " + err.Error()
		}
	}
	if tokenInfo != nil {
		out["token"] = tokenInfo
	}
	if servidor != "" {
		out["servidor"] = strings.Split(strings.TrimSpace(servidor), "\n")
	}
	c.JSON(http.StatusOK, out)
}

// metaAutoSubscribe: al guardar credenciales, suscribe la WABA a la app.
func metaAutoSubscribe(agentID uint, accessToken, wabaID string) {
	if err := metaSubscribeWABA(accessToken, wabaID); err != nil {
		log.Printf("⚠️  [Agent %d] No se pudo suscribir la WABA %s a la app: %v", agentID, wabaID, err)
		return
	}
	log.Printf("✅ [Agent %d] WABA %s suscrita a los webhooks de la app", agentID, wabaID)
}

// diagTokenInfo — qué es el token y a qué activos de Meta le da acceso
// (debug_token). Sirve para errores como "Viewer cannot access the provided
// Paid Message Account": si el ID de esa cuenta no aparece en los activos,
// hay que darle acceso a quien generó el token.
func diagTokenInfo(token string) map[string]interface{} {
	appID, secret := os.Getenv("META_APP_ID"), os.Getenv("META_APP_SECRET")
	if token == "" || appID == "" || secret == "" {
		return nil
	}
	u := fmt.Sprintf("https://graph.facebook.com/v22.0/debug_token?input_token=%s&access_token=%s",
		url.QueryEscape(token), url.QueryEscape(appID+"|"+secret))
	resp, err := (&http.Client{Timeout: 8 * time.Second}).Get(u)
	if err != nil {
		return map[string]interface{}{"error": err.Error()}
	}
	defer resp.Body.Close()
	var r struct {
		Data struct {
			Type           string   `json:"type"`
			Application    string   `json:"application"`
			UserID         string   `json:"user_id"`
			ExpiresAt      int64    `json:"expires_at"`
			Scopes         []string `json:"scopes"`
			GranularScopes []struct {
				Scope     string   `json:"scope"`
				TargetIDs []string `json:"target_ids"`
			} `json:"granular_scopes"`
		} `json:"data"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return map[string]interface{}{"error": err.Error()}
	}
	if r.Error != nil {
		return map[string]interface{}{"error": r.Error.Message}
	}
	activos := map[string][]string{}
	for _, g := range r.Data.GranularScopes {
		activos[g.Scope] = g.TargetIDs
	}
	vence := "nunca"
	if r.Data.ExpiresAt > 0 {
		vence = time.Unix(r.Data.ExpiresAt, 0).Format("2006-01-02 15:04")
	}
	return map[string]interface{}{
		"tipo": r.Data.Type, "app": r.Data.Application, "usuario": r.Data.UserID,
		"vence": vence, "permisos": r.Data.Scopes, "activos": activos,
	}
}
