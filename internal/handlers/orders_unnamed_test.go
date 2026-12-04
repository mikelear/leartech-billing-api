package handlers

// A NEW PURCHASE HAS NO CLUSTER NAME, AND TWO OF THEM MUST COEXIST.
//
// The cluster is named during setup, which is AFTER payment — so an order created by
// "continue to payment" carries cluster_name = ''. The handler has always intended to
// allow that ("a blank name skips the uniqueness guard"), and it did: it skipped the
// APPLICATION check. The database's UNIQUE (tenant_id, cluster_name) counted '' as a
// value, so the first unnamed order took the slot for every later one and the next
// purchase died with 500 `create order`.
//
// Measured on the build cluster, 2026-12-04: order 5e36a8bd (blank, awaiting_payment)
// blocked every subsequent purchase for the tenant. migration 0002 makes the unique
// index PARTIAL (`WHERE cluster_name <> ''`) so the two agree.
//
// These tests pin the application half — the half that can be asserted without a
// database. The index itself is asserted by
// TestMigration0002MakesTheClusterIndexPartial.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mikelear/leartech-billing-api/internal/payments"
	"github.com/mikelear/leartech-billing-api/internal/store"
	"github.com/mikelear/leartech-billing-api/internal/subscription"
)

func postOrder(t *testing.T, r http.Handler, body map[string]string) (int, string) {
	t.Helper()
	b, _ := json.Marshal(body)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/orders", bytes.NewReader(b)))
	return w.Code, w.Body.String()
}

// TWO UNNAMED ORDERS. The second is the one that answered 500 in production.
//
// proven-by: TestTwoUnnamedOrdersCoexist
func TestTwoUnnamedOrdersCoexist(t *testing.T) {
	h := New(store.NewFake(), payments.NewMock(), subscription.Noop{}, nil)
	r := testRouter(h, "tenant-1", "user-1")

	for i := 1; i <= 2; i++ {
		code, body := postOrder(t, r, map[string]string{"planCode": "payg", "promoCode": "onboarding-launch"})
		if code != http.StatusCreated {
			t.Fatalf("unnamed order %d: %d %s\n\nA customer buys one cluster at a time and names it "+
				"during setup, so two unauthored purchases are legitimate; refusing the "+
				"second is the 500 the SPA shows as `create order`.", i, code, body)
		}
	}
}

// A NAMED cluster keeps ONE order. The handler refuses it before the insert, which is
// what makes "an order already exists for this cluster" a 409 rather than a constraint
// violation surfacing as a 500.
//
// proven-by: TestASecondOrderForANamedClusterIsRefused
func TestASecondOrderForANamedClusterIsRefused(t *testing.T) {
	h := New(store.NewFake(), payments.NewMock(), subscription.Noop{}, nil)
	r := testRouter(h, "tenant-1", "user-1")

	if code, body := postOrder(t, r, map[string]string{"planCode": "payg", "clusterName": "acme-eu"}); code != http.StatusCreated {
		t.Fatalf("first named order: %d %s", code, body)
	}
	code, body := postOrder(t, r, map[string]string{"planCode": "payg", "clusterName": "acme-eu"})
	if code != http.StatusConflict {
		t.Fatalf("second order for the same named cluster = %d, want 409: %s", code, body)
	}
}
