#!/usr/bin/env bash
# Integration flows for the billing/subscription/cluster chain.
#
# DUAL MODE:
#   PREVIEW (CI PR): the preview deploys billing-api alone, with the Noop
#     subscription client and the mock PSP — so the preview subset asserts
#     health and that the API surface is auth-gated.
#   STAGING (E2E_BILLING_BASE + E2E_SUBS_BASE set, or STAGING_URL): the full
#     cross-service flows against the deployed stack: the promo happy path
#     (campaign → order £0 → paid → clusterless subscription minted → bind
#     names the cluster) and the failure paths (unknown promo 409 reason=unknown,
#     reuse 409 reason=already_redeemed, bind with no subscription 404,
#     bind twice 409).
#
# results.json (the end2end task's contract): success=true iff every check in
# the active mode passed.
set -uo pipefail

MODE="preview"
BASE="${PREVIEW_SERVICE_URL:-}"
BILLING_BASE="${E2E_BILLING_BASE:-${STAGING_URL:-}}"
SUBS_BASE="${E2E_SUBS_BASE:-https://subscription-api-ship-proven.jx.leartech.com}"
if [[ -n "$BILLING_BASE" ]]; then
  MODE="staging"
  BASE="$BILLING_BASE"
fi

RESULTS=end2end/results.json
PASS=0; FAIL=0
note() { echo "[e2e] $*"; }
ok()   { PASS=$((PASS+1)); note "PASS: $*"; }
bad()  { FAIL=$((FAIL+1)); note "FAIL: $*"; }

# req BILLSUBS METHOD PATH [JSON] — billsubs = billing|subs; sets STATUS, body in /tmp/e2e-body.
req() {
  local svc="$1" method="$2" path="$3" body="${4:-}"
  local base="$BASE"
  [[ "$svc" == "subs" ]] && base="$SUBS_BASE"
  local args=(-s -o /tmp/e2e-body -w '%{http_code}' -X "$method" "$base$path")
  [[ -n "$body" ]] && args+=(-H 'Content-Type: application/json' -d "$body")
  [[ -n "${TOKEN:-}" ]] && args+=(-H "Authorization: Bearer $TOKEN")
  STATUS=$(curl "${args[@]}")
  cat /tmp/e2e-body 2>/dev/null
}

check() { # NAME EXPECTED_STATUS [FILTER EXPECTED_VALUE]
  local name="$1" want="$2" filter="${3:-}" wantval="${4:-}"
  local verdict=true
  [[ "$STATUS" != "$want" ]] && verdict=false
  if [[ -n "$filter" && "$verdict" == true ]]; then
    local got; got=$(jq -r "$filter" /tmp/e2e-body 2>/dev/null)
    [[ "$got" != "$wantval" ]] && verdict=false
  fi
  if [[ "$verdict" == true ]]; then ok "$name"; else bad "$name (status=$STATUS want=$want $(head -c 120 /tmp/e2e-body 2>/dev/null))"; fi
}

health() {
  req billing GET /health/live; [[ "$STATUS" == "200" ]] && ok "billing health 200" || bad "billing health=$STATUS"
  req billing GET /api/v1/orders
  case "$STATUS" in
    200|401|403) ok "billing orders gated ($STATUS)";;
    *) bad "billing orders unexpectedly $STATUS";;
  esac
}

staging_flows() {
  if [[ -z "${TOKEN:-}" ]]; then bad "no TOKEN"; return; fi
  local TENANT="${E2E_TENANT:-00000000-0000-0000-0000-000000000001}"

  # billing-api rejects an unknown code at order time.
  req billing POST /api/v1/orders "{\"planCode\":\"payg\",\"promoCode\":\"NO-SUCH-CODE-42\"}"
  check "unknown promo rejected" 409 '.reason' 'unknown'

  # subscription-api mints the campaign (a single-use one).
  local CODE="E2E-$(date +%s)"
  req subs POST /api/v1/promos "{\"code\":\"$CODE\",\"budgetOverrideMicros\":150000000,\"maxRedemptions\":1}"
  check "campaign created" 201 '.code' "$CODE"

  req billing POST /api/v1/orders "{\"planCode\":\"payg\",\"promoCode\":\"$CODE\"}"
  check "promo order priced £0" 201 '.amountMicros' '0'
  local ORDER; ORDER=$(jq -r .id /tmp/e2e-body 2>/dev/null)

  req billing POST "/api/v1/orders/$ORDER/pay"
  check "promo order pays" 200 '.order.status' 'paid'

  # The clusterless subscription minted (the credit).
  req subs GET /api/v1/subscriptions
  check "listing answers" 200
  local FOUND; FOUND=$(jq -r --arg o "$ORDER" '[.items[]|select(.orderId==$o and .status=="active" and .clusterName=="")]|length' /tmp/e2e-body 2>/dev/null)
  [[ "$FOUND" == "1" ]] && ok "unbound credit exists for the order" || bad "unbound credit count=$FOUND"

  # Reuse the promo: refused with the machine reason (already_redeemed when the
  # redemption row exists; exhausted when the campaign cap fired first).
  req billing POST /api/v1/orders "{\"planCode\":\"payg\",\"promoCode\":\"$CODE\"}"
  local REASON; REASON=$(jq -r .reason /tmp/e2e-body 2>/dev/null)
  if [[ "$STATUS" == "409" && ( "$REASON" == "already_redeemed" || "$REASON" == "exhausted" ) ]]; then
    ok "promo reuse rejected ($REASON)"
  else
    bad "promo reuse (status=$STATUS reason=$REASON)"
  fi

  # Bind: an order with no subscription (the zero uuid cannot exist).
  req subs POST /api/v1/subscriptions/bind "{\"tenantId\":\"$TENANT\",\"orderId\":\"00000000-0000-0000-0000-000000000000\",\"clusterName\":\"e2e-no-sub-$(date +%s)-gke\"}"
  check "bind without subscription 404" 404

  # Bind the credit to a UNIQUE cluster name (runs repeat), then the same name again.
  local CLUSTER="e2e-$(date +%s)-gke"
  req subs POST /api/v1/subscriptions/bind "{\"tenantId\":\"$TENANT\",\"orderId\":\"$ORDER\",\"clusterName\":\"$CLUSTER\"}"
  check "bind names the cluster" 200 '.clusterName' "$CLUSTER"

  req subs POST /api/v1/subscriptions/bind "{\"tenantId\":\"$TENANT\",\"orderId\":\"$ORDER\",\"clusterName\":\"$CLUSTER\"}"
  check "bind twice is refused" 409
}

note "mode=$MODE billing=$BASE subs=$SUBS_BASE"
health
if [[ "$MODE" == "staging" ]]; then staging_flows; fi

jq -n --argjson p "$PASS" --argjson f "$FAIL" --arg m "$MODE" \
  '{success: ($f==0), checks: {passed: $p, failed: $f}, mode: $m}' > "$RESULTS"
note "passed=$PASS failed=$FAIL"
[[ "$FAIL" == "0" ]]
