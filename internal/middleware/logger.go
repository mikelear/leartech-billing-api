package middleware

import (
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
)

// RequestLogger emits one structured record per HTTP request via the
// zerolog global logger configured in internal/logging.
//
// Per Hub/status/structured-logging-standard.md the record uses the
// standard field vocabulary — snake_case names that Loki queries can
// key off uniformly across services:
//
//	msg="request" level=info ts=<rfc3339-nano>
//	service=<value> method=<GET|POST|…> path=<url-path>
//	status=<http-status> duration_ms=<int> client_ip=<remote-addr>
//
// High-cardinality request identifiers (trace_id, request_id) belong
// in the JSON body — never promoted to Loki stream labels. This
// middleware stays field-only and defers label wiring to Promtail /
// Alloy.
func RequestLogger() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		path := c.Request.URL.Path
		method := c.Request.Method

		c.Next()

		log.Info().
			Str("method", method).
			Str("path", path).
			Int("status", c.Writer.Status()).
			Int64("duration_ms", time.Since(start).Milliseconds()).
			Str("client_ip", c.ClientIP()).
			Msg("request")
	}
}
