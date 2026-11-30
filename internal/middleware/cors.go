package middleware

// This file wires the CORS middleware — config-driven, credential-aware,
// safe-closed default.
//
// The service is called cross-origin from browser UIs (the ShipProven
// portal, auth-ui, …). Without CORS handling the browser refuses to read
// any response (it also refuses to send preflight, so protected routes is entirely
// unreachable from a browser). This middleware:
//
//   - Echoes Access-Control-Allow-Origin when the request's Origin header
//     is in the ALLOWED_ORIGINS list (exact match — no wildcard-with-
//     credentials, no scheme/port fuzzing).
//   - Signals credentialled requests (Access-Control-Allow-Credentials:
//     true) so browsers include the Authorization bearer.
//   - Vary: Origin so shared caches don't serve one tenant's response to
//     another tenant.
//   - Handles preflight (OPTIONS) with 204 + the allow headers/methods,
//     short-circuiting BEFORE downstream handlers run (so protected routes auth
//     doesn't 401 the preflight, which by CORS spec must be
//     unauthenticated).
//   - Empty allow-list = SAFE closed state: no Access-Control-* headers
//     ever emitted; browsers block cross-origin the same way they did
//     before this middleware existed. Same-origin traffic and server-to-
//     server calls (which typically don't send Origin, and don't care
//     whether the response has CORS headers) continue to work.
//
// See internal/config Config.CORSAllowedOrigins for the env-var contract.

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// Allowed methods echoed on preflight — the union of what any current or
// near-future protected route may need. OPTIONS itself is always included.
const corsAllowMethods = "GET, POST, PUT, PATCH, DELETE, OPTIONS"

// Allowed request headers echoed on preflight. Authorization is required
// for any future bearer-authed surface; Content-Type covers JSON POST bodies.
const corsAllowHeaders = "Authorization, Content-Type"

// CORS returns a gin middleware that applies the CORS policy above.
//
// allowedOrigins is compared byte-for-byte against the request's Origin
// header — no scheme fuzzing, no subdomain wildcard, no trailing-slash
// normalisation. Origin is a well-defined browser header (RFC 6454); if
// the overlay writes `https://portal.leartech.com` the origin sent by
// Chrome is `https://portal.leartech.com` and matching is trivial.
//
// The middleware is safe to attach at the ROOT of the router (before
// health/docs/metrics and before protected routes). Public endpoints get the same
// CORS treatment as the auth-gated ones — the browser needs the headers
// on every response, and preflight must complete BEFORE auth runs.
func CORS(allowedOrigins []string) gin.HandlerFunc {
	// Snapshot into a set for O(1) membership checks. An empty allow-list
	// collapses to the safe-closed branch below with no per-request lookup.
	allowed := make(map[string]struct{}, len(allowedOrigins))
	for _, o := range allowedOrigins {
		if o = strings.TrimSpace(o); o != "" {
			allowed[o] = struct{}{}
		}
	}

	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")

		// Non-CORS request: no Origin header, browser doesn't care about
		// Access-Control-*. Skip cleanly — do NOT emit CORS headers on
		// same-origin responses (would confuse cache validators).
		if origin == "" {
			c.Next()
			return
		}

		// Vary: Origin unconditionally when the request had one — even a
		// disallowed origin — so shared caches key on it. Some caches
		// (Cloudflare, Varnish) will otherwise fuse a disallowed 200 and
		// an allowed 200 into the same cache entry.
		c.Writer.Header().Add("Vary", "Origin")

		_, ok := allowed[origin]
		if !ok {
			// Disallowed origin: emit NO Access-Control-* headers. The
			// browser refuses to read the response — that's the point.
			// Preflight still needs a terminal status to complete the
			// browser's fetch, so short-circuit OPTIONS with 204 (with no
			// CORS headers, so the preflight is treated as a failure and
			// the actual request is never sent).
			if c.Request.Method == http.MethodOptions {
				c.AbortWithStatus(http.StatusNoContent)
				return
			}
			c.Next()
			return
		}

		// Allowed origin: echo it verbatim + credentials true so the
		// browser attaches the Authorization bearer.
		h := c.Writer.Header()
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Access-Control-Allow-Credentials", "true")

		// Preflight: OPTIONS with Access-Control-Request-Method. Answer
		// 204 with the allowed methods/headers + a modest max-age so
		// browsers can cache the negotiation. Do NOT chain c.Next() —
		// downstream handlers must not see the preflight (in particular,
		// the protected routes auth middleware MUST NOT 401 it: CORS preflight is
		// unauthenticated by spec).
		if c.Request.Method == http.MethodOptions {
			h.Set("Access-Control-Allow-Methods", corsAllowMethods)
			h.Set("Access-Control-Allow-Headers", corsAllowHeaders)
			h.Set("Access-Control-Max-Age", "600")
			c.AbortWithStatus(http.StatusNoContent)
			return
		}

		c.Next()
	}
}
