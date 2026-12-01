package handlers

import (
	"bytes"
	"encoding/json"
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
	var paid store.Order
	_ = json.Unmarshal(w.Body.Bytes(), &paid)
	if paid.Status != store.OrderPaid {
		t.Errorf("after pay status = %q, want paid", paid.Status)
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
	var paid store.Order
	_ = json.Unmarshal(w.Body.Bytes(), &paid)
	if paid.Status != store.OrderPaid {
		t.Errorf("status = %q, want paid", paid.Status)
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
