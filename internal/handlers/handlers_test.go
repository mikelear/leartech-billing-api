package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/mikelear/leartech-go-common/pkg/auth"

	"github.com/mikelear/leartech-billing-api/internal/payments"
	"github.com/mikelear/leartech-billing-api/internal/store"
	"github.com/mikelear/leartech-billing-api/internal/subscription"
)

// withClaims injects verified TokenClaims on the context, as MultiAudience would.
func withClaims(tenant, user string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(auth.TokenClaimsKey, &auth.TokenClaims{TenantID: tenant, UserID: user})
		c.Next()
	}
}

func testRouter(h *Handler, tenant, user string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	grp := r.Group("/api/v1")
	grp.Use(withClaims(tenant, user))
	h.RegisterGated(grp, func(c *gin.Context) { c.Next() }, func(c *gin.Context) { c.Next() })
	h.RegisterPublic(grp)
	return r
}

// A promotion order is created at £0, pays via the mock, and ends paid. The Noop
// subscription client means subscription-api is not a hard dependency here.
//
// proven-by: TestOrder_PromoFlowEndsPaid
func TestOrder_PromoFlowEndsPaid(t *testing.T) {
	h := New(store.NewFake(), payments.NewMock(), subscription.Noop{}, nil)
	r := testRouter(h, "tenant-1", "user-1")

	// create
	body, _ := json.Marshal(map[string]string{"planCode": "payg", "clusterName": "acme-eu", "promoCode": "LAUNCH-2026"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
	if w.Code != http.StatusCreated {
		t.Fatalf("create order: %d %s", w.Code, w.Body.String())
	}
	var created store.Order
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	if created.AmountMicros != 0 {
		t.Errorf("promo order amount = %d, want 0", created.AmountMicros)
	}
	if created.Status != store.OrderAwaitingPayment {
		t.Errorf("status = %q, want awaiting_payment", created.Status)
	}

	// pay
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders/"+created.ID+"/pay", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("pay: %d %s", w.Code, w.Body.String())
	}
	var payResp struct {
		Order store.Order `json:"order"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &payResp)
	if payResp.Order.Status != store.OrderPaid {
		t.Errorf("after pay status = %q, want paid", payResp.Order.Status)
	}
}

// payg without a promo is priced at £150m.
func TestOrder_PaygIsPriced(t *testing.T) {
	h := New(store.NewFake(), payments.NewMock(), subscription.Noop{}, nil)
	r := testRouter(h, "tenant-1", "user-1")
	body, _ := json.Marshal(map[string]string{"planCode": "payg", "clusterName": "acme-eu"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
	var o store.Order
	_ = json.Unmarshal(w.Body.Bytes(), &o)
	if o.AmountMicros != 150_000_000 {
		t.Errorf("payg amount = %d, want 150000000", o.AmountMicros)
	}
}

// A second order for the same cluster is a 409 (one order per cluster).
func TestOrder_OnePerCluster(t *testing.T) {
	h := New(store.NewFake(), payments.NewMock(), subscription.Noop{}, nil)
	r := testRouter(h, "tenant-1", "user-1")
	body, _ := json.Marshal(map[string]string{"planCode": "payg", "clusterName": "dup"})
	for i, want := range []int{http.StatusCreated, http.StatusConflict} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
		if w.Code != want {
			t.Errorf("attempt %d: code = %d, want %d", i, w.Code, want)
		}
	}
}

// An order is only visible to its own tenant.
func TestOrder_TenantFenced(t *testing.T) {
	st := store.NewFake()
	h := New(st, payments.NewMock(), subscription.Noop{}, nil)
	// tenant-1 creates an order
	r1 := testRouter(h, "tenant-1", "user-1")
	body, _ := json.Marshal(map[string]string{"planCode": "payg", "clusterName": "c"})
	w := httptest.NewRecorder()
	r1.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
	var o store.Order
	_ = json.Unmarshal(w.Body.Bytes(), &o)

	// tenant-2 cannot read it
	r2 := testRouter(h, "tenant-2", "user-2")
	w = httptest.NewRecorder()
	r2.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/orders/"+o.ID, nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("cross-tenant read = %d, want 404", w.Code)
	}
}

// A NEW purchase omits clusterName: the order is created (named later at setup),
// pays, and ends paid without assigning a subscription yet.
//
// proven-by: TestOrder_ClusterlessPurchaseEndsPaid
func TestOrder_ClusterlessPurchaseEndsPaid(t *testing.T) {
	h := New(store.NewFake(), payments.NewMock(), subscription.Noop{}, nil)
	r := testRouter(h, "tenant-1", "user-1")

	body, _ := json.Marshal(map[string]string{"planCode": "payg", "promoCode": "LAUNCH-2026"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
	if w.Code != http.StatusCreated {
		t.Fatalf("create clusterless order: %d %s", w.Code, w.Body.String())
	}
	var o store.Order
	_ = json.Unmarshal(w.Body.Bytes(), &o)
	if o.ClusterName != "" {
		t.Errorf("clusterName = %q, want empty", o.ClusterName)
	}

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders/"+o.ID+"/pay", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("pay clusterless: %d %s", w.Code, w.Body.String())
	}
	var payResp struct {
		Order store.Order `json:"order"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &payResp)
	if payResp.Order.Status != store.OrderPaid {
		t.Errorf("status = %q, want paid", payResp.Order.Status)
	}
}

// Two clusterless purchases both succeed — the one-per-cluster guard only applies to
// a named cluster.
func TestOrder_ClusterlessNotDeduped(t *testing.T) {
	h := New(store.NewFake(), payments.NewMock(), subscription.Noop{}, nil)
	r := testRouter(h, "tenant-1", "user-1")
	body, _ := json.Marshal(map[string]string{"planCode": "payg"})
	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
		if w.Code != http.StatusCreated {
			t.Errorf("clusterless order %d: code = %d, want 201", i, w.Code)
		}
	}
}

// planCode is still required.
func TestOrder_PlanCodeRequired(t *testing.T) {
	h := New(store.NewFake(), payments.NewMock(), subscription.Noop{}, nil)
	r := testRouter(h, "tenant-1", "user-1")
	body, _ := json.Marshal(map[string]string{"clusterName": "c"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
	if w.Code != http.StatusBadRequest {
		t.Errorf("missing planCode: code = %d, want 400", w.Code)
	}
}

// stubAsyncProvider is a PSP that returns requires_payment (like Stripe) and whose
// webhook verifier we drive directly, to prove the async settle path without network.
type stubAsyncProvider struct{ ref, status string }

func (s stubAsyncProvider) Charge(_ context.Context, c payments.Charge) (payments.Result, error) {
	if c.AmountMicros <= 0 {
		return payments.Result{Status: payments.StatusSucceeded, Provider: "stub"}, nil
	}
	return payments.Result{Status: payments.StatusRequiresPayment, ProviderRef: s.ref, ClientSecret: "cs_test", Provider: "stub"}, nil
}
func (s stubAsyncProvider) Name() string { return "stub" }
func (s stubAsyncProvider) VerifyWebhook(_ []byte, _ string) (string, string, bool, error) {
	return s.ref, s.status, true, nil
}

// An async payment: pay returns 202 + clientSecret and leaves the order awaiting;
// the webhook then settles it to paid (and the entitlement runs for a named cluster).
//
// proven-by: TestStripeWebhook_SettlesOrder
func TestStripeWebhook_SettlesOrder(t *testing.T) {
	st := store.NewFake()
	prov := stubAsyncProvider{ref: "pi_123", status: payments.StatusSucceeded}
	h := New(st, prov, subscription.Noop{}, nil)
	r := testRouter(h, "tenant-1", "user-1")

	// A non-zero, cluster-named order (so entitlement runs on settle).
	body, _ := json.Marshal(map[string]string{"planCode": "payg", "clusterName": "acme-prod"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
	var o store.Order
	_ = json.Unmarshal(w.Body.Bytes(), &o)

	// pay => 202 Accepted, order still awaiting
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders/"+o.ID+"/pay", nil))
	if w.Code != http.StatusAccepted {
		t.Fatalf("pay async: code = %d, want 202; body %s", w.Code, w.Body.String())
	}
	if cur, _ := st.GetOrder(context.Background(), o.ID); cur.Status != store.OrderAwaitingPayment {
		t.Errorf("order status = %q, want awaiting_payment before webhook", cur.Status)
	}

	// webhook => settles to paid
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/stripe", bytes.NewReader([]byte("{}"))))
	if w.Code != http.StatusOK {
		t.Fatalf("webhook: code = %d, want 200", w.Code)
	}
	if cur, _ := st.GetOrder(context.Background(), o.ID); cur.Status != store.OrderPaid {
		t.Errorf("order status = %q, want paid after webhook", cur.Status)
	}
}

// A failed-payment webhook leaves the order failed.
func TestStripeWebhook_FailedLeavesOrderFailed(t *testing.T) {
	st := store.NewFake()
	prov := stubAsyncProvider{ref: "pi_fail", status: payments.StatusFailed}
	h := New(st, prov, subscription.Noop{}, nil)
	r := testRouter(h, "tenant-1", "user-1")
	body, _ := json.Marshal(map[string]string{"planCode": "payg", "clusterName": "acme-prod"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
	var o store.Order
	_ = json.Unmarshal(w.Body.Bytes(), &o)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders/"+o.ID+"/pay", nil))
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/stripe", bytes.NewReader([]byte("{}"))))
	if cur, _ := st.GetOrder(context.Background(), o.ID); cur.Status != store.OrderFailed {
		t.Errorf("order status = %q, want failed", cur.Status)
	}
}

// The mock provider has no webhook verifier — the route 404s.
func TestStripeWebhook_NoProvider404(t *testing.T) {
	h := New(store.NewFake(), payments.NewMock(), subscription.Noop{}, nil)
	r := testRouter(h, "tenant-1", "user-1")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/stripe", bytes.NewReader([]byte("{}"))))
	if w.Code != http.StatusNotFound {
		t.Errorf("webhook with mock: code = %d, want 404", w.Code)
	}
}

// stubSubs lets a test decide per-call what subscription-api answers.
type stubSubs struct {
	assign       func(subscription.AssignRequest) error
	grant        func(subscription.GrantPromoRequest) error
	validate     func(subscription.ValidatePromoRequest) (*subscription.PromoGrant, error)
	features     func() ([]subscription.Feature, error)
	plan         func(code string) (*subscription.Plan, error)
	grantFeature func(subscription.GrantFeatureRequest) error
	// granted records every GrantFeature call, so a test can say what was granted.
	granted *[]subscription.GrantFeatureRequest
}

func (s stubSubs) AssignPlan(_ context.Context, r subscription.AssignRequest) error {
	if s.assign == nil {
		return nil
	}
	return s.assign(r)
}
func (s stubSubs) GrantPromo(_ context.Context, r subscription.GrantPromoRequest) error {
	if s.grant == nil {
		return nil
	}
	return s.grant(r)
}
func (s stubSubs) ValidatePromo(_ context.Context, r subscription.ValidatePromoRequest) (*subscription.PromoGrant, error) {
	if s.validate == nil {
		return &subscription.PromoGrant{}, nil
	}
	return s.validate(r)
}

// The catalogue and the plan price default to the Noop's — the seeded plans and the
// blockchain add-on — so a test that is not about pricing keeps working unchanged.
func (s stubSubs) ListFeatures(ctx context.Context) ([]subscription.Feature, error) {
	if s.features == nil {
		return subscription.Noop{}.ListFeatures(ctx)
	}
	return s.features()
}

func (s stubSubs) GetPlan(ctx context.Context, code string) (*subscription.Plan, error) {
	if s.plan == nil {
		return subscription.Noop{}.GetPlan(ctx, code)
	}
	return s.plan(code)
}

func (s stubSubs) GrantFeature(_ context.Context, r subscription.GrantFeatureRequest) error {
	if s.granted != nil {
		*s.granted = append(*s.granted, r)
	}
	if s.grantFeature == nil {
		return nil
	}
	return s.grantFeature(r)
}

// TestOrder_InvalidPromoIsRejectedWithReason proves an order naming a code that
// subscription-api rejects answers 409 {error: promo_invalid, reason} and is never
// created at £0.
func TestOrder_InvalidPromoIsRejectedWithReason(t *testing.T) {
	for _, reason := range []string{"expired", "already_redeemed", "not_assigned", "unknown"} {
		h := New(store.NewFake(), payments.NewMock(), stubSubs{validate: func(subscription.ValidatePromoRequest) (*subscription.PromoGrant, error) {
			return nil, &subscription.ValidatePromoError{Reason: reason}
		}}, nil)
		r := testRouter(h, "tenant-1", "user-1")
		body, _ := json.Marshal(map[string]string{"planCode": "payg", "clusterName": "acme-eu", "promoCode": "SP-BAD1-CODE"})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
		if w.Code != http.StatusConflict {
			t.Fatalf("reason %s: create = %d %s", reason, w.Code, w.Body.String())
		}
		var resp struct {
			Error  string `json:"error"`
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		if resp.Error != "promo_invalid" || resp.Reason != reason {
			t.Errorf("reason %s: body = %+v", reason, resp)
		}
	}
}

// TestOrder_PromoUnreachableRefusesZero proves a subscription-api outage answers
// 503 rather than guessing a £0 order on the caller's word.
func TestOrder_PromoUnreachableRefusesZero(t *testing.T) {
	h := New(store.NewFake(), payments.NewMock(), stubSubs{validate: func(subscription.ValidatePromoRequest) (*subscription.PromoGrant, error) {
		return nil, errors.New("connection refused")
	}}, nil)
	r := testRouter(h, "tenant-1", "user-1")
	body, _ := json.Marshal(map[string]string{"planCode": "payg", "clusterName": "acme-eu", "promoCode": "WHATEVER"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
}

// TestPay_PromoGrantFailureFailsOrder proves a £0 promo-covered order whose grant
// fails ends FAILED, not paid-without-entitlement.
func TestPay_PromoGrantFailureFailsOrder(t *testing.T) {
	h := New(store.NewFake(), payments.NewMock(), stubSubs{grant: func(subscription.GrantPromoRequest) error {
		return errors.New("grant rejected")
	}}, nil)
	r := testRouter(h, "tenant-1", "user-1")
	body, _ := json.Marshal(map[string]string{"planCode": "payg", "clusterName": "acme-eu", "promoCode": "LAUNCH-2026"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
	var created store.Order
	_ = json.Unmarshal(w.Body.Bytes(), &created)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders/"+created.ID+"/pay", nil))
	if w.Code != http.StatusBadGateway {
		t.Fatalf("pay = %d %s", w.Code, w.Body.String())
	}
	updated, _ := h.store.GetOrder(context.Background(), created.ID)
	if updated.Status != store.OrderFailed {
		t.Errorf("order status = %q, want failed", updated.Status)
	}
}

// TestPay_ClusterlessOrderAssignsSubscription proves a NEW purchase (no cluster
// name) still mints its subscription at pay — the credit that "Add a cluster"
// later consumes. The order carries its id, so bind can find it.
func TestPay_ClusterlessOrderAssignsSubscription(t *testing.T) {
	var gotAssign subscription.AssignRequest
	h := New(store.NewFake(), payments.NewMock(), stubSubs{assign: func(r subscription.AssignRequest) error {
		gotAssign = r
		return nil
	}}, nil)
	r := testRouter(h, "tenant-1", "user-1")

	body, _ := json.Marshal(map[string]string{"planCode": "payg"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
	var created store.Order
	_ = json.Unmarshal(w.Body.Bytes(), &created)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders/"+created.ID+"/pay", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("pay = %d %s", w.Code, w.Body.String())
	}
	if gotAssign.OrderID != created.ID {
		t.Errorf("assign orderId = %q, want the order's id", gotAssign.OrderID)
	}
	if gotAssign.ClusterName != "" {
		t.Errorf("assign clusterName = %q, want empty (clusterless until the build)", gotAssign.ClusterName)
	}
}

// TestPay_PromoPlanHintOverridesAssignPlan proves a valid promo carrying a
// planCode assigns THAT plan, and an errored validation falls back to the order's
// plan without failing the pay.
func TestPay_PromoPlanHintOverridesAssignPlan(t *testing.T) {
	for _, tc := range []struct {
		name     string
		validate func(subscription.ValidatePromoRequest) (*subscription.PromoGrant, error)
		wantPlan string
	}{
		{"promo names the plan", func(subscription.ValidatePromoRequest) (*subscription.PromoGrant, error) {
			return &subscription.PromoGrant{PlanCode: "enterprise"}, nil
		}, "enterprise"},
		{"validation error falls back", func() func(subscription.ValidatePromoRequest) (*subscription.PromoGrant, error) {
			calls := 0
			return func(subscription.ValidatePromoRequest) (*subscription.PromoGrant, error) {
				calls++
				if calls == 1 {
					return &subscription.PromoGrant{}, nil // create-time: valid
				}
				return nil, errors.New("down") // pay-time: unavailable
			}
		}(), "payg"},
	} {
		var gotPlan string
		h := New(store.NewFake(), payments.NewMock(), stubSubs{
			validate: tc.validate,
			assign:   func(r subscription.AssignRequest) error { gotPlan = r.PlanCode; return nil },
		}, nil)
		r := testRouter(h, "tenant-1", "user-1")
		body, _ := json.Marshal(map[string]string{"planCode": "payg", "promoCode": "SOME-CODE"})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
		var created store.Order
		_ = json.Unmarshal(w.Body.Bytes(), &created)
		w = httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders/"+created.ID+"/pay", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: pay = %d %s", tc.name, w.Code, w.Body.String())
		}
		if gotPlan != tc.wantPlan {
			t.Errorf("%s: assigned plan = %q, want %q", tc.name, gotPlan, tc.wantPlan)
		}
	}
}

// TestPay_ClusterlessOrderPassesPromoCode proves the assign carries the promo code
// so the subscription row can render the Promo flag.
func TestPay_ClusterlessOrderPassesPromoCode(t *testing.T) {
	var gotAssign subscription.AssignRequest
	h := New(store.NewFake(), payments.NewMock(), stubSubs{assign: func(r subscription.AssignRequest) error {
		gotAssign = r
		return nil
	}}, nil)
	r := testRouter(h, "tenant-1", "user-1")
	body, _ := json.Marshal(map[string]string{"planCode": "payg", "promoCode": "SOME-CODE"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
	var created store.Order
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders/"+created.ID+"/pay", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("pay = %d %s", w.Code, w.Body.String())
	}
	if gotAssign.PromoCode != "SOME-CODE" {
		t.Errorf("assign promoCode = %q", gotAssign.PromoCode)
	}
}

// TestPay_ClusterlessOrderGrantsPromo proves a clusterless order's pay still
// grants the promo (recording the redemption) — the single-use rule; without
// it the same code mints unlimited free orders.
func TestPay_ClusterlessOrderGrantsPromo(t *testing.T) {
	var grantCalls int
	var gotGrant subscription.GrantPromoRequest
	h := New(store.NewFake(), payments.NewMock(), stubSubs{
		validate: func(subscription.ValidatePromoRequest) (*subscription.PromoGrant, error) {
			return &subscription.PromoGrant{}, nil
		},
		assign: func(subscription.AssignRequest) error { return nil },
		grant: func(r subscription.GrantPromoRequest) error {
			grantCalls++
			gotGrant = r
			return nil
		},
	}, nil)
	r := testRouter(h, "tenant-1", "user-1")
	body, _ := json.Marshal(map[string]string{"planCode": "payg", "promoCode": "SOME-CODE"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
	var created store.Order
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders/"+created.ID+"/pay", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("pay = %d %s", w.Code, w.Body.String())
	}
	if grantCalls != 1 {
		t.Fatalf("grant calls = %d, want 1 (the redemption)", grantCalls)
	}
	if gotGrant.OrderID != created.ID || gotGrant.ClusterName != "" {
		t.Errorf("grant = %+v", gotGrant)
	}
}
