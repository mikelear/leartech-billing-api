package handlers

import "github.com/gin-gonic/gin"

// RegisterMetrics mounts /metrics (placeholder — wire a Prometheus handler when
// metrics are added; kept so main's wiring matches the golden shape).
func RegisterMetrics(r *gin.Engine) {
	r.GET("/metrics", func(c *gin.Context) { c.String(200, "# no metrics yet\n") })
}
