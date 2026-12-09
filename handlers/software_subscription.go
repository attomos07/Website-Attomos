package handlers

// software_subscription.go — suscripción del SOFTWARE (planes por giro,
// "v-optica") separada del plan de agentes.
//
// La tabla subscriptions guarda el plan de agentes (Proton, Neutron,
// Electron, gratuito). El software se guarda en el ClientProject del
// cliente. Así un cliente puede tener las dos cosas a la vez, cada una con
// su propio cobro en Stripe, y comprar el agente él solo desde /plans sin
// perder su sistema. Las dos usan el mismo cliente de Stripe.

import (
	"errors"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"attomos/config"
	"attomos/models"
	"attomos/payments"

	stripe "github.com/stripe/stripe-go/v78"
	"github.com/stripe/stripe-go/v78/paymentintent"
	stripesub "github.com/stripe/stripe-go/v78/subscription"
)

// ── Checkout ────────────────────────────────────────────────────────────────

// startSoftwareSubscription crea la suscripción del software en Stripe y la
// guarda en el proyecto del cliente (todavía sin pagar). No toca el plan de
// agentes del cliente.
func startSoftwareSubscription(svc *payments.StripeService, userID uint, customerID string, plan *models.VerticalPlan) (*stripe.Subscription, error) {
	planID := VerticalPlanPrefix + plan.Slug
	project := EnsureClientProject(userID, planID)
	if project == nil {
		return nil, errors.New("no se pudo preparar el proyecto del cliente")
	}
	if project.HasSoftware() {
		return nil, errSoftwareAlreadyActive
	}

	// Un intento anterior que no se pagó: se cancela para no dejarlo colgado.
	if project.StripeSubscriptionID != "" {
		if _, err := svc.CancelSubscription(project.StripeSubscriptionID); err != nil {
			log.Printf("⚠️  [CHECKOUT] No se pudo cancelar el intento anterior del software %s: %v", project.StripeSubscriptionID, err)
		}
	}

	productID, amountCents, err := verticalPlanStripePrice(svc, plan)
	if err != nil {
		return nil, err
	}
	log.Printf("✅ [CHECKOUT] Software %s | Producto: %s | $%.2f MXN al mes", planID, productID, float64(amountCents)/100)

	stripeSub, err := svc.CreateSubscriptionWithAmount(customerID, productID, amountCents, "mxn", map[string]string{
		"plan":    planID,
		"kind":    "software",
		"user_id": strconv.FormatUint(uint64(userID), 10),
	})
	if err != nil {
		return nil, err
	}

	priceID := ""
	if stripeSub.Items != nil && len(stripeSub.Items.Data) > 0 && stripeSub.Items.Data[0].Price != nil {
		priceID = stripeSub.Items.Data[0].Price.ID
	}
	config.DB.Model(project).Updates(map[string]any{
		"plan_id":                planID,
		"stripe_subscription_id": stripeSub.ID,
		"stripe_price_id":        priceID,
		"subscription_status":    models.SoftwareSubInactive,
		"amount_cents":           amountCents,
		"cancel_at_period_end":   false,
	})
	return stripeSub, nil
}

var errSoftwareAlreadyActive = errors.New("ya tienes este sistema activo")

// activateSoftwareFromPaymentIntent confirma el primer pago del software y
// lo activa. Revisa que el pago sea de la factura de SU suscripción.
func activateSoftwareFromPaymentIntent(piID string, userID uint, planID string) (*models.Payment, error) {
	stripe.Key = os.Getenv("STRIPE_SECRET_KEY")

	var project models.ClientProject
	if err := config.DB.Where("user_id = ?", userID).First(&project).Error; err != nil || project.StripeSubscriptionID == "" {
		return nil, errors.New("no se encontró la suscripción del sistema")
	}

	pi, err := paymentintent.Get(piID, &stripe.PaymentIntentParams{
		Params: stripe.Params{Expand: []*string{stripe.String("latest_charge"), stripe.String("invoice")}},
	})
	if err != nil {
		return nil, fmt.Errorf("PaymentIntent no encontrado: %w", err)
	}
	if pi.Status != stripe.PaymentIntentStatusSucceeded {
		return nil, fmt.Errorf("pago no completado, status: %s", pi.Status)
	}
	if pi.Invoice == nil || pi.Invoice.Subscription == nil || pi.Invoice.Subscription.ID != project.StripeSubscriptionID {
		return nil, errors.New("el pago no corresponde a la suscripción del sistema")
	}

	// Fechas del periodo desde Stripe
	updates := map[string]any{"subscription_status": models.SoftwareSubActive, "cancel_at_period_end": false}
	if ss, err := stripesub.Get(project.StripeSubscriptionID, nil); err == nil {
		start := time.Unix(ss.CurrentPeriodStart, 0)
		end := time.Unix(ss.CurrentPeriodEnd, 0)
		updates["current_period_start"] = &start
		updates["current_period_end"] = &end
	} else {
		now := time.Now()
		end := now.AddDate(0, 1, 0)
		updates["current_period_start"] = &now
		updates["current_period_end"] = &end
	}
	reopenClientProject(&project)
	updates["status"] = project.Status
	config.DB.Model(&project).Updates(updates)
	log.Printf("✅ [CONFIRM] Software %s activado para el usuario %d", planID, userID)

	return recordSoftwarePayment(userID, piID, pi.Invoice.ID, chargeIDOf(pi), pi.Amount, string(pi.Currency), planID, "Suscripción Attomos - "+verticalPlanDisplayName(planID))
}

func chargeIDOf(pi *stripe.PaymentIntent) string {
	if pi.LatestCharge != nil {
		return pi.LatestCharge.ID
	}
	return ""
}

// recordSoftwarePayment guarda el pago en la tabla payments (la misma del
// historial de facturación). Va ligado a la fila de subscriptions del
// cliente, que es donde vive su cliente de Stripe.
func recordSoftwarePayment(userID uint, piID, invoiceID, chargeID string, amount int64, currency, planID, desc string) (*models.Payment, error) {
	if piID != "" {
		var existing models.Payment
		if config.DB.Where("stripe_payment_intent_id = ?", piID).First(&existing).Error == nil {
			return &existing, nil
		}
	}
	var sub models.Subscription
	config.DB.Where("user_id = ?", userID).First(&sub)

	now := time.Now()
	payment := models.Payment{
		UserID:                userID,
		SubscriptionID:        sub.ID,
		StripePaymentIntentID: piID,
		StripeInvoiceID:       invoiceID,
		StripeChargeID:        chargeID,
		Amount:                amount,
		Currency:              currency,
		Status:                "succeeded",
		PaymentMethod:         "card",
		Plan:                  planID,
		BillingCycle:          "monthly",
		Description:           desc,
		PaidAt:                &now,
	}
	if err := config.DB.Create(&payment).Error; err != nil {
		log.Printf("❌ [SOFTWARE] Error guardando pago: %v", err)
		return &payment, nil
	}
	return &payment, nil
}

// ── Webhook ─────────────────────────────────────────────────────────────────
// Cada función regresa true si el evento era del software (y ya se atendió);
// si regresa false, el webhook sigue con la lógica del plan de agentes.

func softwareProjectBySub(stripeSubID string) (*models.ClientProject, bool) {
	if stripeSubID == "" {
		return nil, false
	}
	var p models.ClientProject
	if err := config.DB.Where("stripe_subscription_id = ?", stripeSubID).First(&p).Error; err != nil {
		return nil, false
	}
	return &p, true
}

func invoiceSubID(inv *stripe.Invoice) string {
	if inv != nil && inv.Subscription != nil {
		return inv.Subscription.ID
	}
	return ""
}

// handleSoftwareInvoicePaid — pago del software (primer cobro o renovación).
func handleSoftwareInvoicePaid(inv *stripe.Invoice) bool {
	p, ok := softwareProjectBySub(invoiceSubID(inv))
	if !ok {
		return false
	}
	updates := map[string]any{"subscription_status": models.SoftwareSubActive, "cancel_at_period_end": false}
	if inv.Lines != nil {
		for _, line := range inv.Lines.Data {
			// La línea del plan trae el periodo nuevo; las de consumo, el anterior.
			if line.Period != nil && line.Type == stripe.InvoiceLineItemTypeSubscription {
				start := time.Unix(line.Period.Start, 0)
				end := time.Unix(line.Period.End, 0)
				updates["current_period_start"] = &start
				updates["current_period_end"] = &end
				break
			}
		}
	}
	reopenClientProject(p)
	updates["status"] = p.Status
	config.DB.Model(p).Updates(updates)

	piID := ""
	if inv.PaymentIntent != nil {
		piID = inv.PaymentIntent.ID
	}
	chargeID := ""
	if inv.Charge != nil {
		chargeID = inv.Charge.ID
	}
	desc := "Renovación Attomos - " + verticalPlanDisplayName(p.PlanID)
	if inv.BillingReason == stripe.InvoiceBillingReasonSubscriptionCreate {
		desc = "Suscripción Attomos - " + verticalPlanDisplayName(p.PlanID)
	}
	if piID != "" {
		recordSoftwarePayment(p.UserID, piID, inv.ID, chargeID, inv.AmountPaid, string(inv.Currency), p.PlanID, desc)
	}
	log.Printf("✅ [WEBHOOK] Software del usuario %d pagado: $%.2f MXN", p.UserID, float64(inv.AmountPaid)/100)
	return true
}

// handleSoftwareInvoiceFailed — no pasó el cobro del software.
func handleSoftwareInvoiceFailed(inv *stripe.Invoice) bool {
	p, ok := softwareProjectBySub(invoiceSubID(inv))
	if !ok {
		return false
	}
	// Si nunca se pagó (primer intento), se queda inactivo; si ya estaba, atrasado.
	if p.SubscriptionStatus == models.SoftwareSubActive {
		config.DB.Model(p).Update("subscription_status", models.SoftwareSubPastDue)
		log.Printf("⚠️  [WEBHOOK] Software del usuario %d con pago atrasado", p.UserID)
	}
	return true
}

// handleSoftwareSubscriptionUpdated — cambios de estado o de periodo.
func handleSoftwareSubscriptionUpdated(ss *stripe.Subscription) bool {
	p, ok := softwareProjectBySub(ss.ID)
	if !ok {
		return false
	}
	updates := map[string]any{"cancel_at_period_end": ss.CancelAtPeriodEnd}
	switch string(ss.Status) {
	case "active", "trialing":
		updates["subscription_status"] = models.SoftwareSubActive
	case "past_due", "unpaid":
		if p.SubscriptionStatus != models.SoftwareSubInactive {
			updates["subscription_status"] = models.SoftwareSubPastDue
		}
	case "canceled", "incomplete_expired":
		updates["subscription_status"] = models.SoftwareSubCanceled
	}
	if ss.CurrentPeriodStart > 0 && ss.CurrentPeriodEnd > 0 {
		start := time.Unix(ss.CurrentPeriodStart, 0)
		end := time.Unix(ss.CurrentPeriodEnd, 0)
		updates["current_period_start"] = &start
		updates["current_period_end"] = &end
	}
	config.DB.Model(p).Updates(updates)
	return true
}

// handleSoftwareSubscriptionDeleted — se canceló el software.
func handleSoftwareSubscriptionDeleted(ss *stripe.Subscription) bool {
	p, ok := softwareProjectBySub(ss.ID)
	if !ok {
		return false
	}
	// Un intento de compra que nunca se pagó no cancela el sistema.
	if p.SubscriptionStatus == models.SoftwareSubInactive {
		return true
	}
	markClientProjectCancelled(p)
	log.Printf("🗑️  [WEBHOOK] Software del usuario %d cancelado", p.UserID)
	return true
}

// cancelSoftwareForUser — al borrar la cuenta del cliente.
func cancelSoftwareForUser(userID uint) {
	var p models.ClientProject
	if err := config.DB.Where("user_id = ?", userID).First(&p).Error; err != nil {
		return
	}
	if p.StripeSubscriptionID != "" && p.SubscriptionStatus != models.SoftwareSubCanceled {
		if svc, err := payments.NewStripeService(); err == nil {
			if _, err := svc.CancelSubscription(p.StripeSubscriptionID); err != nil {
				log.Printf("⚠️  [User %d] No se pudo cancelar el software %s: %v", userID, p.StripeSubscriptionID, err)
			}
		}
	}
	if p.RailwayProjectID != "" {
		log.Printf("ℹ️  [User %d] Su proyecto de Railway (%s) sigue en tu workspace: bórralo a mano si ya no se usa", userID, p.RailwayProjectID)
	}
	config.DB.Where("user_id = ?", userID).Delete(&models.ProjectUsageCharge{})
	config.DB.Delete(&p)
}

// ── Migración ───────────────────────────────────────────────────────────────

// MigrateLegacySoftwareSubscriptions mueve a su proyecto las suscripciones
// de software que se guardaron en la tabla subscriptions (antes de separar
// software y agentes) y deja esa fila libre para un plan de agentes.
func MigrateLegacySoftwareSubscriptions() {
	var subs []models.Subscription
	if err := config.DB.Where("plan LIKE ?", VerticalPlanPrefix+"%").Find(&subs).Error; err != nil || len(subs) == 0 {
		return
	}
	for _, sub := range subs {
		p := EnsureClientProject(sub.UserID, sub.Plan)
		if p == nil {
			continue
		}
		status := models.SoftwareSubInactive
		switch sub.Status {
		case "active", "trialing":
			status = models.SoftwareSubActive
		case "past_due":
			status = models.SoftwareSubPastDue
		case "canceled":
			status = models.SoftwareSubCanceled
		}
		updates := map[string]any{
			"plan_id":              sub.Plan,
			"subscription_status":  status,
			"current_period_start": sub.CurrentPeriodStart,
			"current_period_end":   sub.CurrentPeriodEnd,
			"cancel_at_period_end": sub.CancelAtPeriodEnd,
		}
		if p.StripeSubscriptionID == "" {
			updates["stripe_subscription_id"] = sub.StripeSubscriptionID
			updates["stripe_price_id"] = sub.StripePriceID
		}
		if status == models.SoftwareSubCanceled {
			updates["status"] = models.ClientProjectCancelled
		}
		config.DB.Model(p).Updates(updates)

		// La fila de subscriptions queda para el plan de agentes (conserva el cliente de Stripe).
		config.DB.Model(&models.Subscription{}).Where("id = ?", sub.ID).Updates(map[string]any{
			"plan":                   "pending",
			"status":                 "inactive",
			"stripe_subscription_id": "",
			"stripe_price_id":        "",
			"current_period_start":   nil,
			"current_period_end":     nil,
			"cancel_at_period_end":   false,
		})
		log.Printf("✅ [MIGRACIÓN] Software del usuario %d movido a su proyecto (%s)", sub.UserID, strings.TrimSpace(sub.Plan))
	}
}
