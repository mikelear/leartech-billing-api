# leartech-billing-api

Billing + Payment Admin service — the commercial front of SP's control plane.

- A customer's **Payment Admin** buys a cluster. One **order == one cluster == one
  subscription** (1:1); a tenant (account) has many.
- billing-api takes payment through a **PSP seam** (`internal/payments`): the **mock**
  provider accepts immediately — during preview, holding a valid token is treated as
  payment accepted, and a promotion code zeroes the amount. A real provider
  (Stripe/GoCardless) drops in behind the same `Provider` interface without touching
  orders.
- On a **succeeded** payment intent, billing-api calls **subscription-api**
  `assign_plan` (and `grant_promo` if the order carried a promotion) over s2s, then
  marks the order `paid`. subscription-api owns the entitlement/budget state;
  billing-api owns orders/payments.

## Control-plane

This is an **sp-control-service**: SP runs it on the controlling cluster to onboard
customers' Payment Admins and sell clusters. It is **NOT** promoted to customer
clusters. It lives in `leartech-sp-control-umbrella` (ship-proven namespace), beside
subscription-api.

## Auth

Resource server for the billing MCP/web (**verify-only** inbound: Issuer + Audience,
`leartech-billing-service`) AND an s2s caller of subscription-api (**dual-role**,
`.authprofile`). Every `/api/v1/*` route requires an RFC 8707 audience-bound bearer;
reads gate on `leartechapi:billing:read`, writes on `leartechapi:billing:write`, and
every route is **tenant-fenced** to the caller's token tenant. The gated routes
additively accept a token audienced to the public billing-web/MCP host
(MultiAudience), because OSS Hydra has no RFC 8693 to re-audience a web/DCR caller's
token.

## Routes

| method | path | gate | purpose |
|---|---|---|---|
| GET  | `/api/v1/orders`          | read  | the caller's tenant's orders |
| GET  | `/api/v1/orders/:id`      | read  | one order (tenant-fenced) |
| POST | `/api/v1/orders`          | write | start a cluster purchase (one per cluster) |
| POST | `/api/v1/orders/:id/pay`  | write | take payment → assign_plan → paid |

## Data

Postgres (`orders`, `payment_intents`). Migrations are a goose post-install/
post-upgrade Job (`migrations.enabled` + `database.secretName`); the chart-packaged
SQL is kept byte-identical to `migrations/` and a test enforces it. Empty
`DATABASE_URL` runs DB-less (preview): `/health` answers and the gated routes stay
auth-closed.

## OpenAPI SDKs

The release pipeline publishes generated clients (`openapi-generation`) as
`@mikelear/leartech-billing-api-*` — the Angular one is what leartech-billing-web
consumes. Publishing runs on the az build cluster (the single openapi publisher);
this repo is registered there as of jx-build-cluster-akv#2357.
