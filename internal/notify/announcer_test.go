package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

type stubS2S struct{ hc *http.Client }

func (s stubS2S) SetAuthHeader(_ context.Context, req *http.Request) error {
	req.Header.Set("Authorization", "Bearer s2s")
	return nil
}
func (s stubS2S) HTTPClient() *http.Client { return s.hc }

// OrderPaid POSTs billing.order.paid to Maestro's announce endpoint with the s2s
// token and the order annotations.
func TestOrderPaid_PostsToMaestro(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody announceRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	a := NewAnnouncer(stubS2S{hc: srv.Client()}, srv.URL, "leartech-billing-api")
	if a == nil {
		t.Fatal("announcer should not be nil with a client + baseURL")
	}
	err := a.OrderPaid(context.Background(), OrderPaidAnnotations{
		Tenant: "t1", OrderID: "o1", ClusterName: "acme-eu", PlanCode: "payg",
	})
	if err != nil {
		t.Fatalf("OrderPaid: %v", err)
	}
	if gotPath != "/api/event_maestro/announce_event" {
		t.Errorf("path = %q", gotPath)
	}
	if gotAuth != "Bearer s2s" {
		t.Errorf("auth = %q", gotAuth)
	}
	if gotBody.Name != EventOrderPaid || gotBody.Annotations["cluster_name"] != "acme-eu" {
		t.Errorf("body = %+v", gotBody)
	}
}

// A nil Announcer (dormant) is a no-op.
func TestOrderPaid_NilIsNoop(t *testing.T) {
	var a *Announcer
	if err := a.OrderPaid(context.Background(), OrderPaidAnnotations{}); err != nil {
		t.Errorf("nil announcer should be a no-op, got %v", err)
	}
	if NewAnnouncer(nil, "", "x") != nil {
		t.Error("NewAnnouncer with no client/baseURL should return nil")
	}
}
