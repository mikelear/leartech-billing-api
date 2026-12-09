package subscription

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// stubAuth sets a fixed bearer so we can assert it was attached.
type stubAuth struct{ called bool }

func (s *stubAuth) SetAuthHeader(_ context.Context, req *http.Request) error {
	s.called = true
	req.Header.Set("Authorization", "Bearer s2s-token")
	return nil
}

// AssignPlan POSTs to /api/v1/subscriptions with the s2s token attached, and treats
// a 409 (already exists) as success.
func TestHTTPClient_AssignPlanPostsWithToken(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	auth := &stubAuth{}
	c := &HTTPClient{BaseURL: srv.URL, HTTP: srv.Client(), Auth: auth}
	if err := c.AssignPlan(context.Background(), AssignRequest{TenantID: "t", ClusterName: "c", PlanCode: "payg", Source: "self_serve"}); err != nil {
		t.Fatalf("AssignPlan: %v", err)
	}
	if gotPath != "/api/v1/subscriptions" {
		t.Errorf("path = %q", gotPath)
	}
	if gotAuth != "Bearer s2s-token" {
		t.Errorf("auth header = %q", gotAuth)
	}
	if !auth.called {
		t.Error("SetAuthHeader was not called")
	}
}

// A 409 from subscription-api (subscription already exists) is not an error.
func TestHTTPClient_ConflictIsOK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
	}))
	defer srv.Close()
	c := &HTTPClient{BaseURL: srv.URL, HTTP: srv.Client(), Auth: &stubAuth{}}
	if err := c.AssignPlan(context.Background(), AssignRequest{TenantID: "t", ClusterName: "c", PlanCode: "payg"}); err != nil {
		t.Fatalf("409 should be OK, got: %v", err)
	}
}

// Noop reports success and calls nothing.
func TestNoop_Succeeds(t *testing.T) {
	var n Noop
	if err := n.AssignPlan(context.Background(), AssignRequest{}); err != nil {
		t.Errorf("Noop.AssignPlan: %v", err)
	}
	if err := n.GrantPromo(context.Background(), GrantPromoRequest{}); err != nil {
		t.Errorf("Noop.GrantPromo: %v", err)
	}
}

// TestHTTPClient_ValidatePromoMapsReason proves a 409 from subscription-api maps
// to a *ValidatePromoError carrying the machine reason, and a 200 decodes the grant.
func TestHTTPClient_ValidatePromoMapsReason(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/promos/validate" {
			t.Errorf("path = %s", r.URL.Path)
		}
		var body ValidatePromoRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Code == "SP-OLD1-CODE" {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "promo_invalid", "reason": "expired"})
			return
		}
		_ = json.NewEncoder(w).Encode(PromoGrant{PlanCode: "payg", BudgetOverrideMicros: 5})
	}))
	defer srv.Close()
	c := &HTTPClient{BaseURL: srv.URL}

	var ve *ValidatePromoError
	_, err := c.ValidatePromo(context.Background(), ValidatePromoRequest{Code: "SP-OLD1-CODE", TenantID: "t", UserID: "u"})
	if !errors.As(err, &ve) || ve.Reason != "expired" {
		t.Fatalf("err = %v, want ValidatePromoError{expired}", err)
	}
	g, err := c.ValidatePromo(context.Background(), ValidatePromoRequest{Code: "SP-0000-1111", TenantID: "t", UserID: "u"})
	if err != nil || g.PlanCode != "payg" || g.BudgetOverrideMicros != 5 {
		t.Fatalf("grant = %+v err = %v", g, err)
	}
}
