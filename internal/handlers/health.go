// Package handlers implements HTTP handlers for the service.
package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// HealthHandler serves /health, /healthz, /health/live and /health/ready.
// Unauthenticated per golden-standard contract #1.
//
// This service is DB-LESS — reads and writes talk to Plan/AgentRun CRDs
// via the k8s controller-runtime client, so readiness needs no external
// dependency check (the k8s client's connectivity is proven by the /plans
// path serving live requests, not by a pre-flight ping).
type HealthHandler struct {
	version string
	gates   []readinessGate
}

// ReadinessReporter is anything that can say whether it is in a serving state.
// Declared as a local interface rather than importing the middleware package so
// health stays dependency-free and testable with a two-line fake.
type ReadinessReporter interface {
	OK() bool
	Err() error
}

type readinessGate struct {
	name     string
	reporter ReadinessReporter
}

// HealthOption configures a HealthHandler. Variadic so existing callers and
// tests constructing NewHealthHandler(version) keep working unchanged.
type HealthOption func(*HealthHandler)

// WithReadinessGate makes /health/ready report 503 while the reporter is not OK.
//
// WHY READINESS AND NOT LIVENESS. A misconfigured dependency is not a reason to
// kill the process — restarting does not fix absent config, so a liveness failure
// would only produce CrashLoopBackOff and destroy the logs that explain the
// fault. Unreadiness is the correct signal: it stalls the rollout, keeps the
// previous healthy pods serving, and shows up in `kubectl rollout status`, while
// /health/live keeps answering 200 so the pod is still inspectable.
//
// This exists because leartech-artifact-api sat fail-closed for hours reporting
// 2/2 Ready with health 200 — the refusal was correct, its invisibility was not.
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
// HEAD are both registered on every endpoint: gin.New() doesn't auto-
// dispatch HEAD to a GET handler, and external uptime checks / load
// balancers routinely use HEAD on /health/* to avoid transferring the
// body.
//
// /health and /healthz are aliases for /health/live so simple external
// probes (docker-compose HEALTHCHECK, k8s liveness with the default
// contract, ShipProven portal uptime checks) resolve to a 200 without
// needing to know the sub-path.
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
//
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
//
// This service is DB-less, so there is still no external dependency to ping —
// cluster connectivity is exercised on the live /plans path. The gates report
// LOCAL construction facts the process already knows, notably whether the bearer
// middleware initialised. Reporting ready while refusing every authenticated
// request hides a problem the platform does not see through; see WithReadinessGate.
//
// @Summary Readiness probe
// @Tags health
// @Success 200	{object}	map[string]string
// @Failure 503	{object}	map[string]string
// @Router /health/ready [get]
func (h *HealthHandler) ready(c *gin.Context) {
	for _, g := range h.gates {
		if !g.reporter.OK() {
			// The reason is fine to expose: it names absent CONFIG KEYS, not the
			// their values, and an operator reading a 503 body is exactly who
			// needs it. go-common's error lists every missing field at once.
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
