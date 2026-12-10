// Package subscription is billing-api's s2s seam to subscription-api. On a paid
// order, billing-api calls assign_plan (and grant_promo if the order carried a
// promotion). Behind an interface with a Noop for dev/preview and a mock in tests —
// subscription-api is not a hard dependency of marking an order paid locally.
//
// proven-by: TestNoop_Succeeds
package subscription

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	gcauth "github.com/mikelear/leartech-go-common/pkg/auth"
)

// AssignRequest asks subscription-api to create the subscription for a cluster.
type AssignRequest struct {
	TenantID    string `json:"tenantId"`
	ClusterName string `json:"clusterName"`
	PlanCode    string `json:"planCode"`
	Source      string `json:"source"`
	OrderID     string `json:"orderId"`
	PromoCode   string `json:"promoCode"`
}

// GrantPromoRequest applies a promotion to a tenant's cluster subscription.
type GrantPromoRequest struct {
	TenantID    string `json:"tenantId"`
	UserID      string `json:"userId"`
	ClusterName string `json:"clusterName"`
	Code        string `json:"code"`
	OrderID     string `json:"orderId"`
}

// ValidatePromoRequest asks whether a code is redeemable by tenant+user. Read-only.
type ValidatePromoRequest struct {
	Code     string `json:"code"`
	TenantID string `json:"tenantId"`
	UserID   string `json:"userId"`
}

// PromoGrant is what a redeemable code grants (subscription-api's answer).
type PromoGrant struct {
	PlanCode             string     `json:"planCode"`
	BudgetOverrideMicros int64      `json:"budgetOverrideMicros"`
	ValidUntil           *time.Time `json:"validUntil"`
}

// ValidatePromoError carries subscription-api's machine reason when a code is not
// redeemable (expired|not_yet_valid|already_redeemed|not_assigned|exhausted|
// inactive|unknown).
type ValidatePromoError struct {
	Reason string
}

func (e *ValidatePromoError) Error() string { return "promo " + e.Reason }

// Client is billing-api's view of subscription-api.
type Client interface {
	AssignPlan(ctx context.Context, r AssignRequest) error
	GrantPromo(ctx context.Context, r GrantPromoRequest) error
	ValidatePromo(ctx context.Context, r ValidatePromoRequest) (*PromoGrant, error)
}

// Noop is the dev/preview client: it does nothing and reports success, so an order
// can be marked paid without a live subscription-api. ValidatePromo accepts any
// code so the preview journey with a promo still works.
type Noop struct{}

// AssignPlan implements Client.
func (Noop) AssignPlan(context.Context, AssignRequest) error { return nil }

// GrantPromo implements Client.
func (Noop) GrantPromo(context.Context, GrantPromoRequest) error { return nil }

// ValidatePromo implements Client — the preview posture: every code is valid.
func (Noop) ValidatePromo(_ context.Context, _ ValidatePromoRequest) (*PromoGrant, error) {
	return &PromoGrant{}, nil
}

// s2sAuth is the narrow slice of go-common's ServiceAuthClient the HTTP client
// needs: mint + attach the outbound s2s token.
type s2sAuth interface {
	SetAuthHeader(ctx context.Context, req *http.Request) error
}

// HTTPClient calls subscription-api over HTTP with an s2s token.
type HTTPClient struct {
	BaseURL string
	HTTP    *http.Client
	Auth    s2sAuth
}

// Assert go-common's ServiceAuthClient satisfies s2sAuth at build time.
var _ s2sAuth = (gcauth.ServiceAuthClient)(nil)

// AssignPlan implements Client — POST /api/v1/subscriptions.
//
// proven-by: TestHTTPClient_AssignPlanPostsWithToken
func (c *HTTPClient) AssignPlan(ctx context.Context, r AssignRequest) error {
	return c.post(ctx, "/api/v1/subscriptions", r)
}

// GrantPromo implements Client — POST /api/v1/promos/grant.
func (c *HTTPClient) GrantPromo(ctx context.Context, r GrantPromoRequest) error {
	return c.post(ctx, "/api/v1/promos/grant", r)
}

func (c *HTTPClient) post(ctx context.Context, path string, body any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Auth != nil {
		if err := c.Auth.SetAuthHeader(ctx, req); err != nil {
			return fmt.Errorf("mint s2s token: %w", err)
		}
	}
	cl := c.HTTP
	if cl == nil {
		cl = http.DefaultClient
	}
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		// 409 (already exists) is acceptable — the subscription is already there.
		if resp.StatusCode == http.StatusConflict {
			return nil
		}
		return fmt.Errorf("subscription-api %s returned HTTP %d", path, resp.StatusCode)
	}
	return nil
}

// ValidatePromo implements Client — POST /api/v1/promos/validate. A 200 answers
// the grant; a 409 answers a *ValidatePromoError carrying the machine reason.
//
// proven-by: TestHTTPClient_ValidatePromoMapsReason
func (c *HTTPClient) ValidatePromo(ctx context.Context, r ValidatePromoRequest) (*PromoGrant, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/v1/promos/validate", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Auth != nil {
		if err := c.Auth.SetAuthHeader(ctx, req); err != nil {
			return nil, fmt.Errorf("mint s2s token: %w", err)
		}
	}
	cl := c.HTTP
	if cl == nil {
		cl = http.DefaultClient
	}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode == http.StatusConflict {
		var e struct {
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(body, &e)
		return nil, &ValidatePromoError{Reason: e.Reason}
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("subscription-api /promos/validate returned HTTP %d", resp.StatusCode)
	}
	var g PromoGrant
	if err := json.Unmarshal(body, &g); err != nil {
		return nil, fmt.Errorf("decode grant: %w", err)
	}
	return &g, nil
}
