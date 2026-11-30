// Package handlers implements HTTP handlers for the service.
package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// HealthHandler serves /health, /healthz, /health/live and /health/ready.
type HealthHandler struct {
	version string
	gates   []readinessGate
}

// ReadinessReporter is anything that can say whether it is in a serving state.
type ReadinessReporter interface {
	OK() bool
	Err() error
}

type readinessGate struct {
	name     string
	reporter ReadinessReporter
}

// HealthOption configures a HealthHandler. Variadic so existing callers and
type HealthOption func(*HealthHandler)

// WithReadinessGate makes /health/ready report 503 while the reporter is not OK.
func WithReadinessGate(name string, r ReadinessReporter) HealthOption {
	return func(h *HealthHandler) {
		h.gates = append(h.gates, readinessGate{name: name, reporter: r})
	}
}

// NewHealthHandler constructs a HealthHandler.
func NewHealthHandler(version string, opts ...HealthOption) *HealthHandler {
	h := &HealthHandler{version: version}
	for _, o := range opts {
		o(h)
	}
	return h
}

// RegisterRoutes wires the health routes onto the given router. GET and
func (h *HealthHandler) RegisterRoutes(r gin.IRouter) {
	r.GET("/health", h.live)
	r.HEAD("/health", h.live)
	r.GET("/healthz", h.live)
	r.HEAD("/healthz", h.live)
	r.GET("/health/live", h.live)
	r.HEAD("/health/live", h.live)
	r.GET("/health/ready", h.ready)
	r.HEAD("/health/ready", h.ready)
}

// live responds 200 once the process is running.
// @Summary Liveness probe
// @Tags health
// @Success 200	{object}	map[string]string
// @Router /health/live [get]
func (h *HealthHandler) live(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"status":  "live",
		"version": h.version,
	})
}

// ready responds 200 when every registered gate is serving, 503 otherwise.
// @Summary Readiness probe
// @Tags health
// @Success 200	{object}	map[string]string
// @Failure 503	{object}	map[string]string
// @Router /health/ready [get]
func (h *HealthHandler) ready(c *gin.Context) {
	for _, g := range h.gates {
		if !g.reporter.OK() {
			// The reason is fine to expose: it names absent CONFIG KEYS, not the
			reason := ""
			if err := g.reporter.Err(); err != nil {
				reason = err.Error()
			}
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"status":  "not-ready",
				"version": h.version,
				"failed":  g.name,
				"reason":  reason,
			})
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"status":  "ready",
		"version": h.version,
	})
}
