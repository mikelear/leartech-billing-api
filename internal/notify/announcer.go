// Package notify announces billing domain events to Maestro. billing-api marks an
// order paid and assigns the plan; it announces billing.order.paid so the
// create-cluster journey and a notification consumer can react, decoupled.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// EventOrderPaid fires when an order is paid and the plan assigned.
const EventOrderPaid = "billing.order.paid"

// s2sClient is the narrow slice of go-common's ServiceAuthClient the announcer needs.
type s2sClient interface {
	SetAuthHeader(ctx context.Context, req *http.Request) error
	HTTPClient() *http.Client
}

// Announcer posts billing events to Maestro. nil = dormant (no s2s / no baseURL):
// orders still complete; a nil Announcer is a no-op so callers do not branch.
type Announcer struct {
	client  s2sClient
	baseURL string
	self    string
}

// NewAnnouncer returns nil when client or baseURL is empty (the dormant posture).
func NewAnnouncer(client s2sClient, baseURL, self string) *Announcer {
	if client == nil || baseURL == "" {
		return nil
	}
	return &Announcer{client: client, baseURL: baseURL, self: self}
}

// OrderPaidAnnotations are the fields a consumer needs when an order is paid.
type OrderPaidAnnotations struct {
	Tenant      string
	OrderID     string
	ClusterName string
	PlanCode    string
}

func (o OrderPaidAnnotations) toMap() map[string]string {
	return map[string]string{
		"tenant":       o.Tenant,
		"order_id":     o.OrderID,
		"cluster_name": o.ClusterName,
		"plan_code":    o.PlanCode,
	}
}

type announceRequest struct {
	Name        string            `json:"name"`
	Annotations map[string]string `json:"annotations"`
	ProducedBy  string            `json:"producedBy"`
}

// OrderPaid announces billing.order.paid. A nil Announcer is a no-op; best-effort —
// a failed announce is returned for the caller to log, the order is already paid.
//
// proven-by: TestOrderPaid_PostsToMaestro
func (a *Announcer) OrderPaid(ctx context.Context, ann OrderPaidAnnotations) error {
	if a == nil {
		return nil
	}
	return a.post(ctx, announceRequest{
		Name:        EventOrderPaid,
		Annotations: ann.toMap(),
		ProducedBy:  a.self,
	})
}

func (a *Announcer) post(ctx context.Context, body announceRequest) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshal announce: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		a.baseURL+"/api/event_maestro/announce_event", bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("build announce request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if aerr := a.client.SetAuthHeader(ctx, req); aerr != nil {
		return fmt.Errorf("attach s2s token: %w", aerr)
	}
	resp, err := a.client.HTTPClient().Do(req)
	if err != nil {
		return fmt.Errorf("post announce: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("maestro announce returned HTTP %d", resp.StatusCode)
	}
	return nil
}
