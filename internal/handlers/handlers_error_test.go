package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mikelear/leartech-billing-api/internal/payments"
	"github.com/mikelear/leartech-billing-api/internal/store"
	"github.com/mikelear/leartech-billing-api/internal/subscription"
)

// failProvider rejects every charge (the PSP-declined path).
type failProvider struct{}

func (failProvider) Charge(context.Context, payments.Charge) (payments.Result, error) {
	return payments.Result{Status: "failed", Provider: "mock"}, nil
}
func (failProvider) Name() string { return "mock" }

// failSubs fails assign_plan (subscription-api unreachable / rejected).
type failSubs struct{}

func (failSubs) AssignPlan(context.Context, subscription.AssignRequest) error {
	return errors.New("assign failed")
}
func (failSubs) GrantPromo(context.Context, subscription.GrantPromoRequest) error { return nil }
func (failSubs) ValidatePromo(context.Context, subscription.ValidatePromoRequest) (*subscription.PromoGrant, error) {
	return &subscription.PromoGrant{}, nil
}
func (failSubs) ListFeatures(ctx context.Context) ([]subscription.Feature, error) {
	return subscription.Noop{}.ListFeatures(ctx)
}
func (failSubs) GetPlan(ctx context.Context, code string) (*subscription.Plan, error) {
	return subscription.Noop{}.GetPlan(ctx, code)
}
func (failSubs) GrantFeature(context.Context, subscription.GrantFeatureRequest) error { return nil }

func createPaygOrder(t *testing.T, h *Handler) store.Order {
	t.Helper()
	r := testRouter(h, "tenant-1", "user-1")
	body, _ := json.Marshal(map[string]string{"planCode": "payg", "clusterName": "acme-eu"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(body)))
	if w.Code != http.StatusCreated {
		t.Fatalf("seed order: %d", w.Code)
	}
	var o store.Order
	_ = json.Unmarshal(w.Body.Bytes(), &o)
	return o
}

// A declined charge returns 402 and leaves the order failed.
//
// proven-by: TestPay_ChargeDeclinedIs402
func TestPay_ChargeDeclinedIs402(t *testing.T) {
	st := store.NewFake()
	h := New(st, failProvider{}, subscription.Noop{}, nil)
	o := createPaygOrder(t, h)

	r := testRouter(h, "tenant-1", "user-1")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders/"+o.ID+"/pay", nil))
	if w.Code != http.StatusPaymentRequired {
		t.Fatalf("declined charge: code = %d, want 402", w.Code)
	}
	got, _ := st.GetOrder(context.Background(), o.ID)
	if got.Status != store.OrderFailed {
		t.Errorf("order status = %q, want failed", got.Status)
	}
}

// A failing subscription assign returns 502 and leaves the order failed (the charge
// succeeded, but the entitlement did not).
//
// proven-by: TestPay_AssignFailureIs502
func TestPay_AssignFailureIs502(t *testing.T) {
	st := store.NewFake()
	h := New(st, payments.NewMock(), failSubs{}, nil)
	o := createPaygOrder(t, h)

	r := testRouter(h, "tenant-1", "user-1")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders/"+o.ID+"/pay", nil))
	if w.Code != http.StatusBadGateway {
		t.Fatalf("assign failure: code = %d, want 502", w.Code)
	}
	got, _ := st.GetOrder(context.Background(), o.ID)
	if got.Status != store.OrderFailed {
		t.Errorf("order status = %q, want failed", got.Status)
	}
}

// Paying an unknown order (or another tenant's) is 404.
//
// proven-by: TestPay_UnknownOrderIs404
func TestPay_UnknownOrderIs404(t *testing.T) {
	h := New(store.NewFake(), payments.NewMock(), subscription.Noop{}, nil)
	r := testRouter(h, "tenant-1", "user-1")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders/does-not-exist/pay", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("unknown order pay = %d, want 404", w.Code)
	}
}
