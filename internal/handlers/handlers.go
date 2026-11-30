// Package handlers is the billing-api REST surface: orders (one per cluster) and
// the pay->provision transition. A Payment Admin buys a cluster; on a succeeded
// payment intent billing-api calls subscription-api assign_plan and the order is
// paid. Tenant-fenced: every route reads the caller's tenant from the token, never
// a body field.
package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/mikelear/leartech-go-common/pkg/auth"

	"github.com/mikelear/leartech-billing-api/internal/payments"
	"github.com/mikelear/leartech-billing-api/internal/store"
	"github.com/mikelear/leartech-billing-api/internal/subscription"
)

// Handler holds the store, the payment provider and the subscription-api client.
type Handler struct {
	store    store.Store
	provider payments.Provider
	subs     subscription.Client
}

// New builds the Handler.
func New(s store.Store, p payments.Provider, subs subscription.Client) *Handler {
	return &Handler{store: s, provider: p, subs: subs}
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
	PlanCode    string `json:"planCode"`
	ClusterName string `json:"clusterName"`
	Region      string `json:"region"`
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
	if err := c.ShouldBindJSON(&req); err != nil || req.PlanCode == "" || req.ClusterName == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "planCode and clusterName are required"})
		return
	}
	ctx := c.Request.Context()
	if existing, _ := h.store.GetOrderByCluster(ctx, tenant, req.ClusterName); existing != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "an order already exists for this cluster"})
		return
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
		Region:       req.Region,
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
// assign the plan and marks the order paid. The mock provider always succeeds
// (holding a valid token is payment accepted during preview); a zero-amount promo
// order the same. This is the pay->provision transition.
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
	res, err := h.provider.Charge(ctx, payments.Charge{OrderID: o.ID, AmountMicros: o.AmountMicros, Currency: o.Currency})
	if err != nil || res.Status != store.IntentSucceeded {
		_ = h.store.SetIntentStatus(ctx, intent.ID, store.IntentFailed, "")
		_ = h.store.SetOrderStatus(ctx, o.ID, store.OrderFailed)
		c.JSON(http.StatusPaymentRequired, gin.H{"error": "payment failed"})
		return
	}
	_ = h.store.SetIntentStatus(ctx, intent.ID, store.IntentSucceeded, res.ProviderRef)

	// Entitlement: tell subscription-api to assign the plan to this cluster. A Noop
	// client (dev/preview) is a no-op, so the order still completes.
	if err := h.subs.AssignPlan(ctx, subscription.AssignRequest{
		TenantID: tenant, ClusterName: o.ClusterName, PlanCode: o.PlanCode, Source: "self_serve",
	}); err != nil {
		_ = h.store.SetOrderStatus(ctx, o.ID, store.OrderFailed)
		c.JSON(http.StatusBadGateway, gin.H{"error": "entitlement failed"})
		return
	}

	// If the order carried a promotion, grant it on the subscription (boosts budget).
	if o.PromoCode != "" {
		_ = h.subs.GrantPromo(ctx, subscription.GrantPromoRequest{
			TenantID: tenant, ClusterName: o.ClusterName, Code: o.PromoCode,
		})
	}

	_ = h.store.SetOrderStatus(ctx, o.ID, store.OrderPaid)
	o.Status = store.OrderPaid
	c.JSON(http.StatusOK, o)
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
