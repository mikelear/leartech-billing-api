// Package handlers is the billing-api REST surface: orders (one per cluster) and
// the pay->provision transition. A Payment Admin buys a cluster; on a succeeded
// payment intent billing-api calls subscription-api assign_plan and the order is
// paid. Tenant-fenced: every route reads the caller's tenant from the token, not
// a body field.
//
// proven-by: TestOrder_TenantFenced
package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"

	"github.com/mikelear/leartech-go-common/pkg/auth"

	"github.com/mikelear/leartech-billing-api/internal/notify"
	"github.com/mikelear/leartech-billing-api/internal/payments"
	"github.com/mikelear/leartech-billing-api/internal/store"
	"github.com/mikelear/leartech-billing-api/internal/subscription"
)

// Handler holds the store, the payment provider and the subscription-api client.
type Handler struct {
	store     store.Store
	provider  payments.Provider
	subs      subscription.Client
	announcer *notify.Announcer // optional; nil = no event emitted (preview/dev)
}

// New builds the Handler. announcer may be nil (dormant: orders still complete, no
// billing.order.paid is emitted).
func New(s store.Store, p payments.Provider, subs subscription.Client, announcer *notify.Announcer) *Handler {
	return &Handler{store: s, provider: p, subs: subs, announcer: announcer}
}

// tenantOf returns the caller's tenant id from the verified token claims. Every
// route is fenced to this — a Payment Admin only ever sees their own tenant's
// orders.
func tenantOf(c *gin.Context) (string, bool) {
	raw, ok := c.Get(auth.TokenClaimsKey)
	if !ok {
		return "", false
	}
	claims, ok := raw.(*auth.TokenClaims)
	if !ok || claims.TenantID == "" {
		return "", false
	}
	return claims.TenantID, true
}

func subjectOf(c *gin.Context) string {
	raw, ok := c.Get(auth.TokenClaimsKey)
	if !ok {
		return ""
	}
	if claims, ok := raw.(*auth.TokenClaims); ok {
		return claims.UserID
	}
	return ""
}

// ── orders ───────────────────────────────────────────────────────────────

func (h *Handler) listOrders(c *gin.Context) {
	tenant, ok := tenantOf(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "no tenant in token"})
		return
	}
	os, err := h.store.ListOrders(c.Request.Context(), tenant)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": os})
}

func (h *Handler) getOrder(c *gin.Context) {
	tenant, ok := tenantOf(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "no tenant in token"})
		return
	}
	o, err := h.store.GetOrder(c.Request.Context(), c.Param("id"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return
	}
	if o == nil || o.TenantID != tenant {
		c.JSON(http.StatusNotFound, gin.H{"error": "order not found"})
		return
	}
	c.JSON(http.StatusOK, o)
}

type createOrderReq struct {
	PlanCode string `json:"planCode"`
	// ClusterName is OPTIONAL. A new purchase leaves it blank — the cluster is named
	// during setup (region/provider too). It is set only when changing an EXISTING
	// cluster's plan, where it identifies the subscription to update.
	ClusterName string `json:"clusterName"`
	PromoCode   string `json:"promoCode"`
}

// createOrder starts a cluster purchase for the caller's tenant. One order per
// cluster (UNIQUE tenant+cluster). Amount is derived from the plan; a promotion
// code zeroes it. Status starts awaiting_payment.
func (h *Handler) createOrder(c *gin.Context) {
	tenant, ok := tenantOf(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "no tenant in token"})
		return
	}
	var req createOrderReq
	if err := c.ShouldBindJSON(&req); err != nil || req.PlanCode == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "planCode is required"})
		return
	}
	ctx := c.Request.Context()
	// A named cluster is one order per cluster; a blank name (a new purchase, named
	// later at setup) skips the uniqueness guard.
	if req.ClusterName != "" {
		existing, err := h.store.GetOrderByCluster(ctx, tenant, req.ClusterName)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
			return
		}
		if existing != nil {
			c.JSON(http.StatusConflict, gin.H{"error": "an order already exists for this cluster"})
			return
		}
	}
	amount := planAmountMicros(req.PlanCode)
	if req.PromoCode != "" {
		amount = 0 // a promotion covers the order during preview
	}
	o := &store.Order{
		TenantID:     tenant,
		CreatedBy:    subjectOf(c),
		PlanCode:     req.PlanCode,
		ClusterName:  req.ClusterName,
		Status:       store.OrderAwaitingPayment,
		AmountMicros: amount,
		Currency:     "GBP",
		PromoCode:    req.PromoCode,
	}
	if err := h.store.CreateOrder(ctx, o); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "create order"})
		return
	}
	c.JSON(http.StatusCreated, o)
}

// payOrder takes payment for an order and, on success, calls subscription-api to
// assign the plan and marks the order paid. This is the pay->provision transition.
//
// proven-by: TestOrder_PromoFlowEndsPaid
func (h *Handler) payOrder(c *gin.Context) {
	tenant, ok := tenantOf(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "no tenant in token"})
		return
	}
	ctx := c.Request.Context()
	o, err := h.store.GetOrder(ctx, c.Param("id"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return
	}
	if o == nil || o.TenantID != tenant {
		c.JSON(http.StatusNotFound, gin.H{"error": "order not found"})
		return
	}
	if o.Status == store.OrderPaid || o.Status == store.OrderActive {
		c.JSON(http.StatusOK, o) // idempotent
		return
	}

	intent := &store.PaymentIntent{
		OrderID: o.ID, Provider: h.provider.Name(), Status: store.IntentRequiresPayment,
		AmountMicros: o.AmountMicros, Currency: o.Currency,
	}
	if err := h.store.CreateIntent(ctx, intent); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "create intent"})
		return
	}
	res, chargeErr := h.provider.Charge(ctx, payments.Charge{OrderID: o.ID, AmountMicros: o.AmountMicros, Currency: o.Currency})
	if chargeErr != nil || res.Status != store.IntentSucceeded {
		logIfErr(h.store.SetIntentStatus(ctx, intent.ID, store.IntentFailed, ""), "mark intent failed", o.ID)
		logIfErr(h.store.SetOrderStatus(ctx, o.ID, store.OrderFailed), "mark order failed", o.ID)
		c.JSON(http.StatusPaymentRequired, gin.H{"error": "payment failed"})
		return
	}
	logIfErr(h.store.SetIntentStatus(ctx, intent.ID, store.IntentSucceeded, res.ProviderRef), "mark intent succeeded", o.ID)

	// Entitlement: assign the plan to the cluster. Only when the order already names
	// a cluster (changing an existing cluster's plan). A new, clusterless purchase is
	// paid here and provisions its subscription later, when cluster setup names it.
	if o.ClusterName != "" {
		if err := h.subs.AssignPlan(ctx, subscription.AssignRequest{
			TenantID: tenant, ClusterName: o.ClusterName, PlanCode: o.PlanCode, Source: "self_serve",
		}); err != nil {
			logIfErr(h.store.SetOrderStatus(ctx, o.ID, store.OrderFailed), "mark order failed", o.ID)
			log.Error().Err(err).Str("order", o.ID).Msg("billing: assign_plan failed; order left failed")
			c.JSON(http.StatusBadGateway, gin.H{"error": "entitlement failed"})
			return
		}
		if o.PromoCode != "" {
			if err := h.subs.GrantPromo(ctx, subscription.GrantPromoRequest{
				TenantID: tenant, ClusterName: o.ClusterName, Code: o.PromoCode,
			}); err != nil {
				// The plan is already assigned; a promo-grant failure is logged, not fatal.
				log.Warn().Err(err).Str("order", o.ID).Str("promo", o.PromoCode).Msg("billing: grant_promo failed")
			}
		}
	}

	if err := h.store.SetOrderStatus(ctx, o.ID, store.OrderPaid); err != nil {
		// Payment taken and plan assigned, but the paid status write failed — surface
		// it so the inconsistency is visible rather than a silent success.
		log.Error().Err(err).Str("order", o.ID).Msg("billing: charged + assigned but failed to mark order paid")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "order paid but status write failed"})
		return
	}
	o.Status = store.OrderPaid

	// Announce billing.order.paid so the create-cluster journey + a notification
	// consumer can react. Best-effort: a nil announcer (preview) or a failed announce
	// does not fail the already-paid order.
	if err := h.announcer.OrderPaid(ctx, notify.OrderPaidAnnotations{
		Tenant: tenant, OrderID: o.ID, ClusterName: o.ClusterName, PlanCode: o.PlanCode,
	}); err != nil {
		log.Warn().Err(err).Str("order", o.ID).Msg("billing: order paid but announce failed")
	}

	c.JSON(http.StatusOK, o)
}

// logIfErr logs a non-nil error from a best-effort status write with the order id,
// so a failed write after a charge is visible rather than silently discarded.
func logIfErr(err error, what, orderID string) {
	if err != nil {
		log.Error().Err(err).Str("order", orderID).Msgf("billing: %s", what)
	}
}

// planAmountMicros is the preview price list. Enterprise is quoted ("contact
// sales"), so it has no self-serve amount here; payg is £150/mo.
func planAmountMicros(code string) int64 {
	switch code {
	case "payg":
		return 150_000_000
	default:
		return 0
	}
}

// RegisterGated mounts the routes with read/write gates. GETs take readGate
// (read|write); mutations take writeGate (write).
func (h *Handler) RegisterGated(r *gin.RouterGroup, readGate, writeGate gin.HandlerFunc) {
	r.GET("/orders", readGate, h.listOrders)
	r.GET("/orders/:id", readGate, h.getOrder)
	r.POST("/orders", writeGate, h.createOrder)
	r.POST("/orders/:id/pay", writeGate, h.payOrder)
}
