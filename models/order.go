package models

import (
	"database/sql/driver"
	"encoding/json"
	"time"

	"gorm.io/gorm"
)

// ============================================
// TIPOS
// ============================================

type OrderStatus string

const (
	OrderStatusPending   OrderStatus = "pending"   // Recibido, sin confirmar
	OrderStatusConfirmed OrderStatus = "confirmed" // Confirmado por el negocio
	OrderStatusPreparing OrderStatus = "preparing" // En cocina / preparación
	OrderStatusReady     OrderStatus = "ready"     // Listo para entrega/retiro
	OrderStatusDelivered OrderStatus = "delivered" // Entregado
	OrderStatusCancelled OrderStatus = "cancelled" // Cancelado
)

type OrderType string

const (
	OrderTypeDelivery    OrderType = "delivery"     // A domicilio
	OrderTypePickup      OrderType = "pickup"       // Para llevar
	OrderTypeDineIn      OrderType = "dine_in"      // Consumo en el local
	OrderTypeLocalPickup OrderType = "local_pickup" // Recoger en local
)

type OrderSource string

const (
	OrderSourceManual OrderSource = "manual"      // Creado manualmente desde el panel
	OrderSourceAgent  OrderSource = "agent"       // Creado por el bot de WhatsApp
	OrderSourceNinda  OrderSource = "ninda"       // Pedidos viejos del marketplace (ya no existe)
	OrderSourcePOS    OrderSource = "pos"         // Abierto por una venta del Punto de venta (clave de rastreo)
	OrderSourceLab    OrderSource = "laboratorio" // Trabajo dado de alta en Laboratorio (ópticas)
)

// ============================================
// ORDERITEM — ítem individual del pedido
// ============================================

type OrderItem struct {
	Name     string  `json:"name"`
	Quantity int     `json:"quantity"`
	Price    float64 `json:"price"`
	Notes    string  `json:"notes,omitempty"`
	// Inventario: artículo con el que se ligó (por id o por nombre) y
	// cuántas piezas se le descontaron (para regresarlas si se cancela).
	ItemID   int64 `json:"itemId,omitempty"`
	StockOut int   `json:"stockOut,omitempty"`
}

type OrderItems []OrderItem

func (oi OrderItems) Value() (driver.Value, error) {
	b, err := json.Marshal(oi)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

func (oi *OrderItems) Scan(v interface{}) error {
	switch val := v.(type) {
	case []byte:
		return json.Unmarshal(val, oi)
	case string:
		return json.Unmarshal([]byte(val), oi)
	}
	return nil
}

// ============================================
// ORDER — pedido completo
// ============================================

type Order struct {
	ID     uint `gorm:"primaryKey" json:"id"`
	UserID uint `gorm:"not null;index" json:"userId"`

	// *uint nullable: pedidos manuales no tienen agente → GORM inserta NULL
	// en lugar de 0, evitando violar el FK fk_orders_agent → agents.id
	AgentID *uint `gorm:"index" json:"agentId"`

	// ── Cliente ──────────────────────────────
	ClientName  string `gorm:"size:255;not null" json:"clientName"`
	ClientPhone string `gorm:"size:50" json:"clientPhone"`

	// ── Contenido del pedido ─────────────────
	Items OrderItems `gorm:"type:json" json:"items"`
	Total float64    `gorm:"default:0" json:"total"`
	Notes string     `gorm:"type:text" json:"notes"`

	// ── Clasificación ────────────────────────
	OrderType OrderType   `gorm:"size:50;default:'pickup';index" json:"orderType"`
	Status    OrderStatus `gorm:"size:50;default:'pending';index" json:"status"`
	Source    OrderSource `gorm:"size:50;default:'manual';index" json:"source"`

	// ── Entrega ──────────────────────────────
	DeliveryAddress string `gorm:"type:text" json:"deliveryAddress"`
	EstimatedTime   int    `gorm:"default:30" json:"estimatedTime"` // minutos

	// ── Pago ─────────────────────────────────
	PaymentMethod string     `gorm:"size:50;default:'cash'" json:"paymentMethod"` // cash | card | transfer | click | payme
	CashReceived  float64    `gorm:"default:0" json:"cashReceived"`               // monto entregado en efectivo
	Paid          bool       `gorm:"default:false;index" json:"paid"`
	PaidAt        *time.Time `json:"paidAt"`

	// ── Rastreo e inventario ─────────────────
	// TrackingCode: clave para que el cliente consulte su pedido en /rastreo.
	TrackingCode string `gorm:"size:20;index" json:"trackingCode"`
	// PosSaleID: venta del Punto de venta que abrió el pedido (ópticas).
	PosSaleID *int64 `gorm:"index" json:"posSaleId,omitempty"`
	// ExternalRef: referencia externa (sesión de Stripe) para no
	// duplicar el pedido si la confirmación llega dos veces.
	ExternalRef string `gorm:"size:255;index" json:"-"`
	// StockApplied: ya se descontó del Inventario (y hay que regresarlo si
	// se cancela o se borra).
	StockApplied bool `gorm:"default:false" json:"stockApplied"`

	// ── Laboratorio (ópticas) ────────────────
	// LabStep: paso del tablero (recibido, en_proceso, corte,
	// control_calidad). Con status "preparing" dice en cuál va.
	LabStep    string `gorm:"size:30" json:"labStep"`
	LabNotes   string `gorm:"type:text" json:"labNotes"`
	LabExterno bool   `gorm:"default:false" json:"labExterno"`
	// LabLimpio: el laboratorio lo quitó de su tablero ("Limpiar columna");
	// sigue en su paso y se ve con "Ver limpiados".
	LabLimpio bool `gorm:"default:false" json:"labLimpio"`
	// LabEntrega: fecha estimada de entrega de este trabajo (la pone el
	// laboratorio). LabExpress: lente express (por ahora solo la etiqueta).
	LabEntrega *time.Time `gorm:"type:date" json:"labEntrega,omitempty"`
	LabExpress bool       `gorm:"default:false" json:"labExpress"`
	RxOD       string     `gorm:"size:120" json:"rxOD"`
	RxOI       string     `gorm:"size:120" json:"rxOI"`
	// Optometría: la orden de laboratorio (hoja) ligada al trabajo;
	// LabSinHoja = el optometrista dijo que esa venta no lleva orden;
	// LabDirecto = el trabajo salió de una orden hecha sin venta.
	LabSheetID *int64 `gorm:"index" json:"labSheetId,omitempty"`
	LabSinHoja bool   `gorm:"default:false" json:"labSinHoja"`
	LabDirecto bool   `gorm:"default:false" json:"labDirecto"`

	// ── Timestamps ───────────────────────────
	CreatedAt time.Time      `json:"createdAt"`
	UpdatedAt time.Time      `json:"updatedAt"`
	DeletedAt gorm.DeletedAt `gorm:"index" json:"-"`

	// ── Relaciones ───────────────────────────
	User  User  `gorm:"foreignKey:UserID" json:"-"`
	Agent Agent `gorm:"foreignKey:AgentID" json:"-"`
}

func (Order) TableName() string { return "orders" }

func (o *Order) IsPending() bool   { return o.Status == OrderStatusPending }
func (o *Order) IsReady() bool     { return o.Status == OrderStatusReady }
func (o *Order) IsCancelled() bool { return o.Status == OrderStatusCancelled }
func (o *Order) IsDelivery() bool  { return o.OrderType == OrderTypeDelivery }
func (o *Order) IsPaid() bool      { return o.Paid }

// MarkPaid marca el pedido como pagado (llamado desde los webhooks de Click/Payme)
func (o *Order) MarkPaid(method string) {
	o.Paid = true
	o.PaymentMethod = method
	now := time.Now()
	o.PaidAt = &now
}
