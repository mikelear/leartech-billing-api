package middleware

// This file wires the CORS middleware — config-driven, credential-aware,

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// Allowed methods echoed on preflight — the union of what any current or
const corsAllowMethods = "GET, POST, PUT, PATCH, DELETE, OPTIONS"

// Allowed request headers echoed on preflight. Authorization is required
const corsAllowHeaders = "Authorization, Content-Type"

// CORS returns a gin middleware that applies the CORS policy above.
func CORS(allowedOrigins []string) gin.HandlerFunc {
	// Snapshot into a set for O(1) membership checks. An empty allow-list
	allowed := make(map[string]struct{}, len(allowedOrigins))
	for _, o := range allowedOrigins {
		if o = strings.TrimSpace(o); o != "" {
			allowed[o] = struct{}{}
		}
	}

	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")

		// Non-CORS request: no Origin header, browser doesn't care about
		if origin == "" {
			c.Next()
			return
		}

		// Vary: Origin unconditionally when the request had one — even a
		c.Writer.Header().Add("Vary", "Origin")

		_, ok := allowed[origin]
		if !ok {
			// Disallowed origin: emit NO Access-Control-* headers. The
			if c.Request.Method == http.MethodOptions {
				c.AbortWithStatus(http.StatusNoContent)
				return
			}
			c.Next()
			return
		}

		// Allowed origin: echo it verbatim + credentials true so the
		h := c.Writer.Header()
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Access-Control-Allow-Credentials", "true")

		// Preflight: OPTIONS with Access-Control-Request-Method. Answer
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
