package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mikelear/leartech-billing-api/internal/payments"
	"github.com/mikelear/leartech-billing-api/internal/store"
	"github.com/mikelear/leartech-billing-api/internal/subscription"
)

// An order that buys an add-on carries its price: the amount is the PLAN ROW's price
// plus each add-on's price from the catalogue — never a switch in this service.
//
// proven-by: TestOrder_AddonsAddToTheAmount
func TestOrder_AddonsAddToTheAmount(t *testing.T) {
	h := New(store.NewFake(), payments.NewMock(), stubSubs{}, nil)
	r := testRouter(h, "tenant-1", "user-1")

	body, _ := json.Marshal(map[string]any{"planCode": "payg", "clusterName": "acme-eu", "features": []string{"blockchain"}})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
	if w.Code != http.StatusCreated {
		t.Fatalf("create with an add-on: %d %s", w.Code, w.Body.String())
	}
	var o store.Order
	_ = json.Unmarshal(w.Body.Bytes(), &o)
	// payg 150_000_000 (the plan row) + blockchain 400_000_000 (the catalogue)
	if o.AmountMicros != 550_000_000 {
		t.Errorf("amount = %d, want 550000000", o.AmountMicros)
	}
	if len(o.Features) != 1 || o.Features[0] != "blockchain" {
		t.Errorf("features = %v, want [blockchain]", o.Features)
	}
}

// A code the catalogue does not know is refused rather than priced at zero.
//
// proven-by: TestOrder_UnknownFeatureIsRejected
func TestOrder_UnknownFeatureIsRejected(t *testing.T) {
	h := New(store.NewFake(), payments.NewMock(), stubSubs{}, nil)
	r := testRouter(h, "tenant-1", "user-1")

	body, _ := json.Marshal(map[string]any{"planCode": "payg", "features": []string{"not-a-feature"}})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unknown feature = %d %s, want 400", w.Code, w.Body.String())
	}
}

// The plan price is the plan row; a code subscription-api does not know is a 400 — not
// a £0 order (the old local switch defaulted to 0 for anything it did not recognise).
//
// proven-by: TestOrder_UnknownPlanIsRejected
func TestOrder_UnknownPlanIsRejected(t *testing.T) {
	h := New(store.NewFake(), payments.NewMock(), stubSubs{
		plan: func(code string) (*subscription.Plan, error) { return nil, subscription.ErrPlanNotFound },
	}, nil)
	r := testRouter(h, "tenant-1", "user-1")

	body, _ := json.Marshal(map[string]any{"planCode": "free-stuff"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unknown plan = %d %s, want 400", w.Code, w.Body.String())
	}
}

// subscription-api unreachable for the price or the catalogue → 502, as the promotion
// check is: refusing to price beats guessing a £0.
//
// proven-by: TestOrder_PricingUnavailableIs502
func TestOrder_PricingUnavailableIs502(t *testing.T) {
	h := New(store.NewFake(), payments.NewMock(), stubSubs{
		plan: func(string) (*subscription.Plan, error) { return nil, context.DeadlineExceeded },
	}, nil)
	r := testRouter(h, "tenant-1", "user-1")
	body, _ := json.Marshal(map[string]any{"planCode": "payg"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("unavailable plan lookup = %d, want 502", w.Code)
	}

	h2 := New(store.NewFake(), payments.NewMock(), stubSubs{
		features: func() ([]subscription.Feature, error) { return nil, context.DeadlineExceeded },
	}, nil)
	r2 := testRouter(h2, "tenant-1", "user-1")
	body2, _ := json.Marshal(map[string]any{"planCode": "payg", "features": []string{"blockchain"}})
	w2 := httptest.NewRecorder()
	r2.ServeHTTP(w2, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body2)))
	if w2.Code != http.StatusServiceUnavailable {
		t.Fatalf("unavailable catalogue = %d, want 502", w2.Code)
	}
}

// The same code twice is one add-on, and whitespace/case are not a second purchase.
//
// proven-by: TestOrder_FeaturesAreNormalised
func TestOrder_FeaturesAreNormalised(t *testing.T) {
	h := New(store.NewFake(), payments.NewMock(), stubSubs{}, nil)
	r := testRouter(h, "tenant-1", "user-1")

	body, _ := json.Marshal(map[string]any{"planCode": "payg", "features": []string{" Blockchain ", "blockchain", ""}})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var o store.Order
	_ = json.Unmarshal(w.Body.Bytes(), &o)
	if len(o.Features) != 1 || o.Features[0] != "blockchain" {
		t.Errorf("features = %v, want one blockchain", o.Features)
	}
	if o.AmountMicros != 550_000_000 {
		t.Errorf("amount = %d, want 550000000 (one add-on, not two)", o.AmountMicros)
	}
}

// On a PAID order each add-on is granted to the subscription that order created — by
// the ORDER id, because a new purchase's subscription is clusterless until setup.
//
// proven-by: TestPay_GrantsEachFeatureToTheSubscription
func TestPay_GrantsEachFeatureToTheSubscription(t *testing.T) {
	var granted []subscription.GrantFeatureRequest
	h := New(store.NewFake(), payments.NewMock(), stubSubs{granted: &granted}, nil)
	r := testRouter(h, "tenant-1", "user-1")

	body, _ := json.Marshal(map[string]any{"planCode": "payg", "features": []string{"blockchain"}})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
	var o store.Order
	_ = json.Unmarshal(w.Body.Bytes(), &o)

	pw := httptest.NewRecorder()
	r.ServeHTTP(pw, httptest.NewRequest(http.MethodPost, "/api/v1/orders/"+o.ID+"/pay", nil))
	if pw.Code != http.StatusOK {
		t.Fatalf("pay = %d %s", pw.Code, pw.Body.String())
	}
	if len(granted) != 1 {
		t.Fatalf("granted %d feature(s), want 1", len(granted))
	}
	g := granted[0]
	if g.Code != "blockchain" || g.OrderID != o.ID || g.TenantID != "tenant-1" {
		t.Errorf("grant = %+v, want blockchain for order %s tenant-1", g, o.ID)
	}
	if g.GrantedBy != o.ID {
		t.Errorf("grantedBy = %q, want the order id (why the add-on is on)", g.GrantedBy)
	}
}

// A paid order whose add-on could not be granted is FAILED, as a failed promo grant is:
// a cluster sold a capability it does not have is worse than a failed order.
//
// proven-by: TestPay_FeatureGrantFailureFailsOrder
func TestPay_FeatureGrantFailureFailsOrder(t *testing.T) {
	h := New(store.NewFake(), payments.NewMock(), stubSubs{
		grantFeature: func(subscription.GrantFeatureRequest) error { return context.DeadlineExceeded },
	}, nil)
	r := testRouter(h, "tenant-1", "user-1")

	body, _ := json.Marshal(map[string]any{"planCode": "payg", "features": []string{"blockchain"}})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
	var o store.Order
	_ = json.Unmarshal(w.Body.Bytes(), &o)

	pw := httptest.NewRecorder()
	r.ServeHTTP(pw, httptest.NewRequest(http.MethodPost, "/api/v1/orders/"+o.ID+"/pay", nil))
	if pw.Code != http.StatusBadGateway {
		t.Fatalf("pay with a failed grant = %d, want 502", pw.Code)
	}
	gw := httptest.NewRecorder()
	r.ServeHTTP(gw, httptest.NewRequest(http.MethodGet, "/api/v1/orders/"+o.ID, nil))
	var after store.Order
	_ = json.Unmarshal(gw.Body.Bytes(), &after)
	if after.Status != store.OrderFailed {
		t.Errorf("order status = %q, want failed", after.Status)
	}
}
