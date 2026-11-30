-- +goose Up
-- Billing schema. An ORDER provisions one CLUSTER (1:1 with a subscription in
-- subscription-api); a tenant has many. A PAYMENT INTENT is the PSP-shaped record of
-- taking payment for an order.

CREATE TABLE orders (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     UUID NOT NULL,                      -- the customer account
    created_by    UUID,                               -- the Payment Admin user
    plan_code     TEXT NOT NULL,                      -- "payg", "enterprise"
    cluster_name  TEXT NOT NULL,                      -- the cluster this order provisions
    region        TEXT NOT NULL DEFAULT '',
    status        TEXT NOT NULL DEFAULT 'draft',      -- draft|awaiting_payment|paid|provisioning|active|failed|cancelled
    amount_micros BIGINT NOT NULL DEFAULT 0,          -- what we'd charge (0 while promo/free)
    currency      TEXT NOT NULL DEFAULT 'GBP',
    promo_code    TEXT NOT NULL DEFAULT '',           -- a promotion applied at order time
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, cluster_name)                  -- one order per cluster
);
CREATE INDEX idx_orders_tenant ON orders(tenant_id);

CREATE TABLE payment_intents (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    order_id      UUID NOT NULL REFERENCES orders(id) ON DELETE CASCADE,
    provider      TEXT NOT NULL,                      -- "mock" now; "stripe" later
    provider_ref  TEXT NOT NULL DEFAULT '',           -- the PSP's id (empty for mock)
    status        TEXT NOT NULL DEFAULT 'requires_payment', -- requires_payment|succeeded|failed
    amount_micros BIGINT NOT NULL DEFAULT 0,
    currency      TEXT NOT NULL DEFAULT 'GBP',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_intents_order ON payment_intents(order_id);

-- +goose Down
DROP TABLE IF EXISTS payment_intents;
DROP TABLE IF EXISTS orders;
