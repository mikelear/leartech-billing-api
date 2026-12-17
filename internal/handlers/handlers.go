// Package handlers is the billing-api REST surface: orders (one per cluster) and
// the pay->provision transition. A Payment Admin buys a cluster; on a succeeded
// payment intent billing-api calls subscription-api assign_plan and the order is
// paid. Tenant-fenced: every route reads the caller's tenant from the token, not
// a body field.
//
// proven-by: TestOrder_TenantFenced
package handlers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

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
	// Features are the add-on codes bought with this cluster — from the catalogue
	// subscription-api serves. Each has to exist there, and each one's price is added to
	// the order's amount.
	// proven-by: TestOrder_UnknownFeatureIsRejected
	Features []string `json:"features"`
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
	features, price, status, ferr := h.priceOrder(ctx, req)
	if ferr != nil {
		c.JSON(status, gin.H{"error": ferr.Error()})
		return
	}
	amount := price
	if req.PromoCode != "" {
		// Only a code subscription-api VALIDATES may zero the amount — the caller's
		// word is not money. An invalid code answers 409 with the machine reason.
		user := subjectOf(c)
		if _, err := h.subs.ValidatePromo(ctx, subscription.ValidatePromoRequest{
			Code: req.PromoCode, TenantID: tenant, UserID: user,
		}); err != nil {
			var ve *subscription.ValidatePromoError
			if errors.As(err, &ve) {
				c.JSON(http.StatusConflict, gin.H{"error": "promo_invalid", "reason": ve.Reason})
				return
			}
			// subscription-api unreachable: refuse rather than guess a £0.
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "promo validation unavailable"})
			return
		}
		amount = 0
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
		Features:     features,
	}
	if err := h.store.CreateOrder(ctx, o); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "create order"})
		return
	}
	c.JSON(http.StatusCreated, o)
}

// priceOrder resolves what this order COSTS and which add-ons it buys.
//
// THE PRICE COMES FROM THE PLAN ROW, not a switch here: a plan's price lives in
// subscription-api's plans table (GET /api/v1/plans/:code) because that row is what the
// subscribe screen renders — a local copy was a second spelling of the same number.
// Each add-on's price is added from the catalogue (GET /api/v1/features); a code the
// catalogue does not know is refused rather than priced at zero.
//
// subscription-api unreachable is a 502, as the promotion check is: refusing beats
// guessing a £0 order.
func (h *Handler) priceOrder(ctx context.Context, req createOrderReq) ([]string, int64, int, error) {
	plan, err := h.subs.GetPlan(ctx, req.PlanCode)
	if errors.Is(err, subscription.ErrPlanNotFound) {
		return nil, 0, http.StatusBadRequest, fmt.Errorf("unknown planCode %q", req.PlanCode)
	}
	if err != nil {
		return nil, 0, http.StatusServiceUnavailable, fmt.Errorf("plan pricing unavailable")
	}
	amount := plan.PriceMicros
	features := normalizeFeatures(req.Features)
	if len(features) == 0 {
		return nil, amount, http.StatusOK, nil
	}
	catalogue, err := h.subs.ListFeatures(ctx)
	if err != nil {
		return nil, 0, http.StatusServiceUnavailable, fmt.Errorf("feature catalogue unavailable")
	}
	byCode := make(map[string]subscription.Feature, len(catalogue))
	for _, f := range catalogue {
		byCode[f.Code] = f
	}
	for _, code := range features {
		f, ok := byCode[code]
		if !ok {
			return nil, 0, http.StatusBadRequest, fmt.Errorf("unknown feature %q", code)
		}
		amount += f.PriceMicros
	}
	return features, amount, http.StatusOK, nil
}

// normalizeFeatures trims, lower-cases and de-duplicates the requested add-on codes, in
// the order they were asked for — one order line per add-on, not per time it was said.
func normalizeFeatures(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		code := strings.ToLower(strings.TrimSpace(raw))
		if code == "" || seen[code] {
			continue
		}
		seen[code] = true
		out = append(out, code)
	}
	return out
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
		c.JSON(http.StatusOK, gin.H{"order": o}) // idempotent, uniform {order} shape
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
	if chargeErr != nil || res.Status == payments.StatusFailed {
		logIfErr(h.store.SetIntentStatus(ctx, intent.ID, store.IntentFailed, res.ProviderRef), "mark intent failed", o.ID)
		logIfErr(h.store.SetOrderStatus(ctx, o.ID, store.OrderFailed), "mark order failed", o.ID)
		c.JSON(http.StatusPaymentRequired, gin.H{"error": "payment failed"})
		return
	}

	// Async provider (stripe, non-zero amount): the charge is not settled yet. Record
	// the provider ref so the webhook can correlate, and hand the client_secret back
	// for the browser to confirm. The order stays awaiting_payment until the webhook
	// reports payment_intent.succeeded, which runs finalizePaidOrder.
	if res.Status == payments.StatusRequiresPayment {
		logIfErr(h.store.SetIntentStatus(ctx, intent.ID, store.IntentRequiresPayment, res.ProviderRef), "mark intent pending", o.ID)
		c.JSON(http.StatusAccepted, gin.H{"order": o, "clientSecret": res.ClientSecret, "provider": res.Provider})
		return
	}

	// Synchronous success (mock, or a promotion-covered £0 stripe order). Return the
	// same {order, ...} shape as the async path so the client parses pay uniformly.
	logIfErr(h.store.SetIntentStatus(ctx, intent.ID, store.IntentSucceeded, res.ProviderRef), "mark intent succeeded", o.ID)
	if status, err := h.finalizePaidOrder(ctx, o); err != nil {
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"order": o, "provider": res.Provider})
}

// finalizePaidOrder runs the post-payment steps once a charge has SETTLED: assign the
// plan + grant the promo (only when the order names a cluster), mark the order paid,
// and announce billing.order.paid. It is shared by the synchronous pay path and the
// async webhook path so both settle an order identically. It mutates o.Status on
// success and returns (httpStatus, err) — (200, nil) when done.
func (h *Handler) finalizePaidOrder(ctx context.Context, o *store.Order) (int, error) {
	// proven-by: TestPay_ClusterlessOrderAssignsSubscription
	cluster := o.ClusterName
	planCode := o.PlanCode
	if o.PromoCode != "" {
		if g, verr := h.subs.ValidatePromo(ctx, subscription.ValidatePromoRequest{
			Code: o.PromoCode, TenantID: o.TenantID, UserID: o.CreatedBy,
		}); verr != nil {
			log.Debug().Err(verr).Str("order", o.ID).Str("promo", o.PromoCode).Msg("billing: promo plan hint unavailable; order plan stands")
		} else if g != nil && g.PlanCode != "" {
			planCode = g.PlanCode
		}
	}
	if err := h.subs.AssignPlan(ctx, subscription.AssignRequest{
		TenantID: o.TenantID, ClusterName: cluster, PlanCode: planCode, Source: "self_serve",
		OrderID: o.ID, PromoCode: o.PromoCode,
	}); err != nil {
		logIfErr(h.store.SetOrderStatus(ctx, o.ID, store.OrderFailed), "mark order failed", o.ID)
		log.Error().Err(err).Str("order", o.ID).Msg("billing: assign_plan failed; order left failed")
		return http.StatusBadGateway, fmt.Errorf("entitlement failed")
	}
	// proven-by: TestPay_ClusterlessOrderGrantsPromo
	if o.PromoCode != "" {
		if err := h.subs.GrantPromo(ctx, subscription.GrantPromoRequest{
			TenantID: o.TenantID, UserID: o.CreatedBy, ClusterName: o.ClusterName,
			Code: o.PromoCode, OrderID: o.ID,
		}); err != nil {
			// A failed grant on a £0 order leaves it paid-without-entitlement.
			//
			// proven-by: TestPay_PromoGrantFailureFailsOrder
			logIfErr(h.store.SetOrderStatus(ctx, o.ID, store.OrderFailed), "mark order failed", o.ID)
			log.Error().Err(err).Str("order", o.ID).Str("promo", o.PromoCode).Msg("billing: grant_promo failed; order failed")
			return http.StatusBadGateway, fmt.Errorf("promotion could not be applied")
		}
	}

	// The add-ons the order bought are granted to the subscription the same way the
	// promotion is — by ORDER id, because a new purchase's subscription is clusterless
	// until setup. A failure fails the order, as a failed promo grant does: a paid order
	// whose add-ons did not arrive is a cluster sold a capability it does not have.
	// proven-by: TestPay_FeatureGrantFailureFailsOrder
	for _, code := range o.Features {
		if err := h.subs.GrantFeature(ctx, subscription.GrantFeatureRequest{
			TenantID: o.TenantID, OrderID: o.ID, ClusterName: o.ClusterName, Code: code, GrantedBy: o.ID,
		}); err != nil {
			logIfErr(h.store.SetOrderStatus(ctx, o.ID, store.OrderFailed), "mark order failed", o.ID)
			log.Error().Err(err).Str("order", o.ID).Str("feature", code).Msg("billing: grant_feature failed; order failed")
			return http.StatusBadGateway, fmt.Errorf("add-on could not be applied")
		}
	}

	if err := h.store.SetOrderStatus(ctx, o.ID, store.OrderPaid); err != nil {
		log.Error().Err(err).Str("order", o.ID).Msg("billing: charged + assigned but failed to mark order paid")
		return http.StatusInternalServerError, fmt.Errorf("order paid but status write failed")
	}
	o.Status = store.OrderPaid

	if err := h.announcer.OrderPaid(ctx, notify.OrderPaidAnnotations{
		Tenant: o.TenantID, OrderID: o.ID, ClusterName: o.ClusterName, PlanCode: o.PlanCode,
	}); err != nil {
		log.Warn().Err(err).Str("order", o.ID).Msg("billing: order paid but announce failed")
	}
	return http.StatusOK, nil
}

// stripeWebhook settles an async Stripe payment. Stripe POSTs a signed event when a
// PaymentIntent succeeds/fails; stripeWebhook verifies the signature, finds the
// intent by its provider ref, and on success runs finalizePaidOrder. The route takes
// no bearer (Stripe presents none); the signature is the auth. A provider without a
// WebhookVerifier (mock) is refused here.
//
// proven-by: TestStripeWebhook_SettlesOrder, TestStripeWebhook_NoProvider404
func (h *Handler) stripeWebhook(c *gin.Context) {
	verifier, ok := h.provider.(payments.WebhookVerifier)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "no webhook provider configured"})
		return
	}
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "read body"})
		return
	}
	ref, status, act, err := verifier.VerifyWebhook(body, c.GetHeader("Stripe-Signature"))
	if err != nil {
		// A bad signature is rejected here (a forged event).
		log.Warn().Err(err).Msg("billing: stripe webhook verification failed")
		c.JSON(http.StatusBadRequest, gin.H{"error": "signature verification failed"})
		return
	}
	if !act {
		c.Status(http.StatusOK) // an event type we don't act on — ack it so Stripe stops retrying
		return
	}

	intent, err := h.store.GetIntentByProviderRef(c.Request.Context(), ref)
	if err != nil || intent == nil {
		// Unknown ref: ack (so Stripe stops), but log — it may be an event for an
		// intent from another environment sharing the webhook.
		log.Warn().Str("ref", ref).Msg("billing: stripe webhook for unknown intent")
		c.Status(http.StatusOK)
		return
	}

	ctx := c.Request.Context()
	if status == payments.StatusFailed {
		logIfErr(h.store.SetIntentStatus(ctx, intent.ID, store.IntentFailed, ref), "mark intent failed", intent.OrderID)
		logIfErr(h.store.SetOrderStatus(ctx, intent.OrderID, store.OrderFailed), "mark order failed", intent.OrderID)
		c.Status(http.StatusOK)
		return
	}

	logIfErr(h.store.SetIntentStatus(ctx, intent.ID, store.IntentSucceeded, ref), "mark intent succeeded", intent.OrderID)
	o, err := h.store.GetOrder(ctx, intent.OrderID)
	if err != nil || o == nil {
		log.Error().Str("order", intent.OrderID).Msg("billing: webhook settled but order not found")
		c.Status(http.StatusOK)
		return
	}
	if o.Status == store.OrderPaid || o.Status == store.OrderActive {
		c.Status(http.StatusOK) // already settled (duplicate webhook) — idempotent
		return
	}
	if _, err := h.finalizePaidOrder(ctx, o); err != nil {
		log.Error().Err(err).Str("order", o.ID).Msg("billing: webhook finalize failed")
		// Still ack 200: Stripe retries don't help a downstream (subscription-api)
		// failure; the order is left failed for a human/retry.
	}
	c.Status(http.StatusOK)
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
// RegisterGated mounts the routes with read/write gates. GETs take readGate
// (read|write); mutations take writeGate (write).
func (h *Handler) RegisterGated(r *gin.RouterGroup, readGate, writeGate gin.HandlerFunc) {
	r.GET("/orders", readGate, h.listOrders)
	r.GET("/orders/:id", readGate, h.getOrder)
	r.POST("/orders", writeGate, h.createOrder)
	r.POST("/orders/:id/pay", writeGate, h.payOrder)
}

// RegisterPublic mounts the ungated routes. The Stripe webhook lives here because
// Stripe presents no token; stripeWebhook verifies the body signature instead.
// proven-by: TestStripeWebhook_SettlesOrder
func (h *Handler) RegisterPublic(r *gin.RouterGroup) {
	r.POST("/webhooks/stripe", h.stripeWebhook)
}
