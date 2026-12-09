package models

import "time"

// ============================================
// PROYECTOS DEL WHITE LABEL (un proyecto de Railway por cliente)
// Se crea cuando el cliente compra un plan por giro ("v-optica"). El admin
// crea el proyecto en Railway a mano y lo vincula desde /admin/projects;
// con eso el sistema sabe cuánto consume el cliente y le cobra el
// excedente en su siguiente factura.
//
// También guarda la SUSCRIPCIÓN DEL SOFTWARE en Stripe. Va aparte de la
// tabla subscriptions (que es la del plan de agentes) para que un cliente
// pueda tener las dos: su sistema y su agente de WhatsApp, cada una con su
// propio cobro. Las dos comparten el mismo cliente de Stripe.
// ============================================

// Estados de la suscripción del software (los mismos nombres que Stripe).
const (
	SoftwareSubInactive = "inactive" // creada, esperando el primer pago
	SoftwareSubActive   = "active"
	SoftwareSubPastDue  = "past_due"
	SoftwareSubCanceled = "canceled"
)

// Estados de un proyecto de cliente.
const (
	ClientProjectPending   = "pending"   // pagó; falta crear/vincular su proyecto
	ClientProjectActive    = "active"    // vinculado y funcionando
	ClientProjectCancelled = "cancelled" // canceló la suscripción
)

// ClientProject — el proyecto de Railway de un cliente del white label.
type ClientProject struct {
	ID     uint   `gorm:"primaryKey" json:"id"`
	UserID uint   `gorm:"uniqueIndex;not null" json:"userId"`
	PlanID string `gorm:"size:80" json:"planId"` // "v-optica"
	Status string `gorm:"size:20;default:pending;index" json:"status"`

	RailwayProjectID     string `gorm:"size:64;index" json:"railwayProjectId"`
	RailwayProjectName   string `gorm:"size:160" json:"railwayProjectName"`
	RailwayEnvironmentID string `gorm:"size:64" json:"railwayEnvironmentId"`
	RailwayDomain        string `gorm:"size:255" json:"railwayDomain"` // xxx.up.railway.app (temporal)
	CustomDomain         string `gorm:"size:255" json:"customDomain"`  // opticax.com
	BucketID             string `gorm:"size:64" json:"bucketId"`
	Notes                string `gorm:"type:text" json:"notes"`

	// Suscripción del software en Stripe (aparte del plan de agentes).
	StripeSubscriptionID string     `gorm:"size:255;index" json:"stripeSubscriptionId"`
	StripePriceID        string     `gorm:"size:255" json:"-"`
	SubscriptionStatus   string     `gorm:"size:20;default:inactive" json:"subscriptionStatus"`
	CurrentPeriodStart   *time.Time `json:"currentPeriodStart"`
	CurrentPeriodEnd     *time.Time `json:"currentPeriodEnd"`
	AmountCents          int64      `json:"amountCents"` // precio mensual con el que se suscribió
	CancelAtPeriodEnd    bool       `json:"cancelAtPeriodEnd"`

	// Última lectura del consumo (mes en curso), para mostrar en paneles.
	LastRailwayUSD float64    `json:"lastRailwayUsd"`
	LastBucketGB   float64    `json:"lastBucketGb"`
	LastSyncedAt   *time.Time `json:"lastSyncedAt"`

	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (ClientProject) TableName() string { return "client_projects" }

// HasSoftware — true si ya pagó el software y no lo ha cancelado
// (un pago atrasado sigue contando: Stripe lo reintenta).
func (p ClientProject) HasSoftware() bool {
	switch p.SubscriptionStatus {
	case SoftwareSubActive, SoftwareSubPastDue, "trialing":
		return true
	}
	return false
}

// SiteURL — la liga del sistema del cliente: su dominio propio o el temporal.
func (p ClientProject) SiteURL() string {
	d := p.CustomDomain
	if d == "" {
		d = p.RailwayDomain
	}
	if d == "" {
		return ""
	}
	return "https://" + d
}

// ProjectUsageCharge — lo que se le agregó a una factura de Stripe por
// consumo: hosting arriba de lo incluido y almacenamiento. Una por factura
// (StripeInvoiceID único), así un reintento del webhook no cobra doble.
type ProjectUsageCharge struct {
	ID              uint      `gorm:"primaryKey" json:"id"`
	ClientProjectID uint      `gorm:"index;not null" json:"clientProjectId"`
	UserID          uint      `gorm:"index;not null" json:"userId"`
	StripeInvoiceID string    `gorm:"size:100;uniqueIndex;not null" json:"stripeInvoiceId"`
	PeriodStart     time.Time `json:"periodStart"`
	PeriodEnd       time.Time `json:"periodEnd"`

	RailwayUSD  float64 `json:"railwayUsd"`  // lo que costó su proyecto en Railway
	IncludedUSD float64 `json:"includedUsd"` // lo que ya viene en el precio del plan
	ExcessUSD   float64 `json:"excessUsd"`
	ExcessMXN   float64 `json:"excessMxn"` // con margen y tipo de cambio
	BucketGB    float64 `json:"bucketGb"`
	StorageMXN  float64 `json:"storageMxn"`
	TotalMXN    float64 `json:"totalMxn"`

	CreatedAt time.Time `json:"createdAt"`
}

func (ProjectUsageCharge) TableName() string { return "project_usage_charges" }
