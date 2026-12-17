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
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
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

// Feature is one catalogue add-on as subscription-api serves it (GET /api/v1/features).
type Feature struct {
	Code        string `json:"code"`
	Name        string `json:"name"`
	Description string `json:"description"`
	PriceMicros int64  `json:"priceMicros"`
}

// Plan is the part of a plan row the order needs: what it costs.
type Plan struct {
	Code             string `json:"code"`
	PriceMicros      int64  `json:"priceMicros"`
	BaseBudgetMicros int64  `json:"baseBudgetMicros"`
}

// GrantFeatureRequest grants one add-on to the subscription a PAID ORDER created —
// by the order id, because a new purchase's subscription is clusterless until setup.
type GrantFeatureRequest struct {
	TenantID    string `json:"tenantId"`
	OrderID     string `json:"orderId"`
	ClusterName string `json:"clusterName,omitempty"`
	Code        string `json:"code"`
	GrantedBy   string `json:"grantedBy,omitempty"`
}

// ErrPlanNotFound is subscription-api answering 404 for a plan code: the order names
// a plan that does not exist, which is the caller's mistake rather than an outage.
var ErrPlanNotFound = errors.New("plan not found")

// Client is billing-api's view of subscription-api.
type Client interface {
	AssignPlan(ctx context.Context, r AssignRequest) error
	GrantPromo(ctx context.Context, r GrantPromoRequest) error
	ValidatePromo(ctx context.Context, r ValidatePromoRequest) (*PromoGrant, error)
	// ListFeatures is the add-on catalogue: what may be bought and what each costs.
	ListFeatures(ctx context.Context) ([]Feature, error)
	// GetPlan reads a plan's price from the plan ROW (the one source of the price).
	// ErrPlanNotFound when the code is not a plan.
	GetPlan(ctx context.Context, code string) (*Plan, error)
	// GrantFeature turns an add-on on for the subscription an order created.
	GrantFeature(ctx context.Context, r GrantFeatureRequest) error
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

// ListFeatures implements Client — the preview posture: the catalogue subscription-api
// SEEDS (the blockchain add-on), so a preview can show the add-on flow without a live
// subscription-api. The real answer comes from GET /api/v1/features.
func (Noop) ListFeatures(context.Context) ([]Feature, error) {
	return []Feature{{
		Code:        "blockchain",
		Name:        "EVM blockchain network",
		Description: "A private proof-of-stake EVM chain with a block explorer.",
		PriceMicros: 400_000_000,
	}}, nil
}

// GetPlan implements Client — the preview posture: the two seeded plans, at the prices
// subscription-api's migration 0008 sets (payg 150_000_000; enterprise quoted).
func (Noop) GetPlan(_ context.Context, code string) (*Plan, error) {
	switch code {
	case "payg":
		return &Plan{Code: "payg", PriceMicros: 150_000_000}, nil
	case "enterprise":
		return &Plan{Code: "enterprise", PriceMicros: 0, BaseBudgetMicros: 100_000_000}, nil
	}
	return nil, ErrPlanNotFound
}

// GrantFeature implements Client — a no-op, as the other writes are.
func (Noop) GrantFeature(context.Context, GrantFeatureRequest) error { return nil }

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

// GrantFeature implements Client — POST /api/v1/features/grant.
func (c *HTTPClient) GrantFeature(ctx context.Context, r GrantFeatureRequest) error {
	return c.post(ctx, "/api/v1/features/grant", r)
}

// get does an authenticated GET and returns the body on 200. A 404 is reported to the
// caller, not turned into an error here: GetPlan maps it to ErrPlanNotFound.
func (c *HTTPClient) get(ctx context.Context, path string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return 0, nil, err
	}
	if c.Auth != nil {
		if err := c.Auth.SetAuthHeader(ctx, req); err != nil {
			return 0, nil, fmt.Errorf("mint s2s token: %w", err)
		}
	}
	cl := c.HTTP
	if cl == nil {
		cl = http.DefaultClient
	}
	resp, err := cl.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, body, nil
}

// ListFeatures implements Client — GET /api/v1/features (the catalogue).
func (c *HTTPClient) ListFeatures(ctx context.Context) ([]Feature, error) {
	status, body, err := c.get(ctx, "/api/v1/features")
	if err != nil {
		return nil, err
	}
	if status/100 != 2 {
		return nil, fmt.Errorf("subscription-api /features returned HTTP %d", status)
	}
	var out struct {
		Items []Feature `json:"items"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode features: %w", err)
	}
	return out.Items, nil
}

// GetPlan implements Client — GET /api/v1/plans/:code. 404 is ErrPlanNotFound.
func (c *HTTPClient) GetPlan(ctx context.Context, code string) (*Plan, error) {
	status, body, err := c.get(ctx, "/api/v1/plans/"+url.PathEscape(code))
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, ErrPlanNotFound
	}
	if status/100 != 2 {
		return nil, fmt.Errorf("subscription-api /plans/%s returned HTTP %d", code, status)
	}
	var p Plan
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("decode plan: %w", err)
	}
	return &p, nil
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
