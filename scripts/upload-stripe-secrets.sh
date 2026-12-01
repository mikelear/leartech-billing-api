#!/usr/bin/env bash
# Upload the Stripe keys into the cluster secret backend (GSM) for billing-api to read
# via an ExternalSecret. Run this on YOUR machine — secrets never flow through an MCP
# or a pipeline. It is PRINTED for review, not executed by any automation.
#
# The ExternalSecret the umbrella defines projects these into a k8s secret
# (default name: billing-stripe-keys) with keys: secret-key, webhook-secret,
# publishable-key. billing-api's chart references that secret by name only.
#
# Usage:
#   STRIPE_SECRET_KEY=sk_...   STRIPE_WEBHOOK_SECRET=whsec_...   STRIPE_PUBLISHABLE_KEY=pk_... \
#   PROJECT=product-first  ./scripts/upload-stripe-secrets.sh
#
# The webhook secret (whsec_...) is shown by Stripe when you create the webhook
# endpoint (https://billing-api-ship-proven.jx.leartech.com/api/v1/webhooks/stripe).
set -euo pipefail

PROJECT="${PROJECT:-product-first}"
: "${STRIPE_SECRET_KEY:?set STRIPE_SECRET_KEY}"
: "${STRIPE_WEBHOOK_SECRET:?set STRIPE_WEBHOOK_SECRET}"
STRIPE_PUBLISHABLE_KEY="${STRIPE_PUBLISHABLE_KEY:-}"

put() { # name value
  local name="$1" value="$2"
  if gcloud secrets describe "$name" --project="$PROJECT" >/dev/null 2>&1; then
    printf '%s' "$value" | gcloud secrets versions add "$name" --project="$PROJECT" --data-file=-
  else
    printf '%s' "$value" | gcloud secrets create "$name" --project="$PROJECT" --replication-policy=automatic --data-file=-
  fi
}

put stripe-secret-key-ship-proven       "$STRIPE_SECRET_KEY"
put stripe-webhook-secret-ship-proven    "$STRIPE_WEBHOOK_SECRET"
[ -n "$STRIPE_PUBLISHABLE_KEY" ] && put stripe-publishable-key-ship-proven "$STRIPE_PUBLISHABLE_KEY"

echo "Uploaded Stripe keys to GSM in $PROJECT. The umbrella ExternalSecret projects"
echo "them into the billing-stripe-keys secret; billing-api reads secret-key +"
echo "webhook-secret from it. Rotate in Stripe + re-run to roll a key."
