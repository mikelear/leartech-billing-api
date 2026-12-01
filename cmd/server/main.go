// Package main is the leartech-billing-api entrypoint.
//
// billing-api is the commercial front of SP's control plane: a Payment Admin buys a
// cluster (an order, one per cluster), billing-api takes payment (mock PSP now —
// holding a valid token is payment accepted; a real provider later behind the same
// interface) and, on success, calls subscription-api assign_plan to grant the
// entitlement. It is a resource server for the billing MCP/web (verify-only inbound)
// AND an s2s caller of subscription-api (dual-role). Control-plane: SP runs it on the
// controlling cluster and it is NOT promoted to customer clusters.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"

	"github.com/mikelear/leartech-go-common/pkg/auth"

	"github.com/mikelear/leartech-billing-api/internal/config"
	"github.com/mikelear/leartech-billing-api/internal/handlers"
	"github.com/mikelear/leartech-billing-api/internal/logging"
	"github.com/mikelear/leartech-billing-api/internal/middleware"
	"github.com/mikelear/leartech-billing-api/internal/notify"
	"github.com/mikelear/leartech-billing-api/internal/payments"
	"github.com/mikelear/leartech-billing-api/internal/store"
	"github.com/mikelear/leartech-billing-api/internal/subscription"
)

var version = "dev"

// @title Leartech Billing API
// @version 0.0.1
// @description Orders (one per cluster) + the pay->provision transition. A Payment Admin buys a cluster; on a succeeded payment intent billing-api calls subscription-api to assign the plan. Every /api/v1/* route requires an RFC 8707 audience-bound bearer token; reads gate on leartechapi:billing:read and writes on leartechapi:billing:write; every route is tenant-fenced to the caller's token tenant.
// @license.name Apache 2.0
// @license.url http://www.apache.org/licenses/LICENSE-2.0.html
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization

// Scope family — reads vs writes. Mirrored in the MCP forwarder gate + the DCR
// ceiling.
const (
	ScopeRead  = "leartechapi:billing:read"
	ScopeWrite = "leartechapi:billing:write"
)

func main() {
	logging.InitFromEnv("leartech-billing-api", version, os.Getenv("CLUSTER_ID"))
	if err := run(); err != nil {
		log.Fatal().Err(err).Msg("server failed")
	}
}

func run() error {
	cfg := config.Load()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	log.Info().Str("port", cfg.Port).Str("log_format", cfg.LogFormat).
		Bool("has_db", cfg.DatabaseURL != "").Msg("starting leartech-billing-api")

	var st store.Store
	if cfg.DatabaseURL != "" {
		pg, err := store.NewPostgresStore(ctx, cfg.DatabaseURL)
		if err != nil {
			return fmt.Errorf("init store: %w", err)
		}
		defer pg.Close()
		st = pg
	} else {
		log.Warn().Msg("DATABASE_URL empty — preview/dev mode (no database)")
	}

	// Payment provider — mock during preview (any authenticated order succeeds).
	pay, err := payments.New(payments.Config{Provider: cfg.PaymentProvider, StripeSecretKey: cfg.StripeSecretKey})
	if err != nil {
		return fmt.Errorf("payments provider: %w", err)
	}
	// Give the Stripe adapter its webhook secret so it can verify inbound events.
	if sp, ok := pay.(*payments.Stripe); ok && cfg.StripeWebhookSecret != "" {
		pay = sp.WithWebhookSecret(cfg.StripeWebhookSecret)
	}
	log.Info().Str("provider", pay.Name()).Msg("billing: payment provider selected")

	// subscription-api s2s client — assign the plan on a paid order. Noop when no
	// s2s creds (dev/preview), so an order still completes locally.
	var subs subscription.Client = subscription.Noop{}
	if cfg.SubscriptionClientID != "" && cfg.SubscriptionClientSecret != "" && cfg.HydraPublicURL != "" && cfg.SubscriptionAPIURL != "" {
		sc, err := auth.NewServiceClient(ctx, auth.Config{
			ServerURL:      cfg.HydraPublicURL,
			ClientID:       cfg.SubscriptionClientID,
			ClientSecret:   cfg.SubscriptionClientSecret,
			TargetAudience: cfg.SubscriptionAPIAudience,
			Audience:       cfg.ServiceAudience,
			OutboundScopes: []string{"leartechapi.internal_services", "leartechapi:subscriptions:write"},
		})
		if err != nil {
			return fmt.Errorf("build subscription s2s client: %w", err)
		}
		subs = &subscription.HTTPClient{BaseURL: cfg.SubscriptionAPIURL, HTTP: &http.Client{Timeout: 10 * time.Second}, Auth: sc}
		log.Info().Str("subscription_api", cfg.SubscriptionAPIURL).Msg("subscription-api wired (s2s)")
	} else {
		log.Info().Msg("subscription-api call disabled (no s2s creds / url) — orders complete locally")
	}

	// Maestro announcer — emits billing.order.paid. Reuses the subscription s2s creds
	// (same Hydra client) minted for Maestro's audience. nil when unconfigured.
	var announcer *notify.Announcer
	if cfg.SubscriptionClientID != "" && cfg.SubscriptionClientSecret != "" && cfg.HydraPublicURL != "" && cfg.MaestroBaseURL != "" {
		mc, err := auth.NewServiceClient(ctx, auth.Config{
			ServerURL:      cfg.HydraPublicURL,
			ClientID:       cfg.SubscriptionClientID,
			ClientSecret:   cfg.SubscriptionClientSecret,
			TargetAudience: cfg.MaestroAudience,
			Audience:       cfg.ServiceAudience,
		})
		if err != nil {
			return fmt.Errorf("build maestro s2s client: %w", err)
		}
		announcer = notify.NewAnnouncer(mc, cfg.MaestroBaseURL, "leartech-billing-api")
		log.Info().Str("maestro", cfg.MaestroBaseURL).Msg("billing.order.paid announcer wired")
	} else {
		log.Info().Msg("maestro announce disabled (no base URL / s2s creds) — no billing.order.paid emitted")
	}

	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(middleware.RequestLogger())
	router.Use(middleware.CORS(cfg.CORSAllowedOrigins))

	authMw, authState := middleware.BearerAuthWithState(cfg.Auth)
	extras := buildExtraVerifiers(ctx, cfg)

	handlers.NewHealthHandler(version,
		handlers.WithReadinessGate("auth", authState),
	).RegisterRoutes(router)
	handlers.RegisterMetrics(router)

	grp := router.Group("/api/v1")
	if st != nil {
		h := handlers.New(st, pay, subs, announcer)
		primary := mustVerifier(ctx, cfg)
		readGate := middleware.MultiAudience(primary, extras, ScopeRead, ScopeWrite)
		writeGate := middleware.MultiAudience(primary, extras, ScopeWrite)
		h.RegisterGated(grp, readGate, writeGate)
		h.RegisterPublic(grp)
		log.Info().Str("audience", cfg.Auth.Audience).Int("extra_audiences", len(extras)).
			Msg("billing: routes registered")
	} else {
		grp.Use(authMw)
		grp.Any("/*any", func(c *gin.Context) { c.AbortWithStatus(http.StatusServiceUnavailable) })
	}

	srv := &http.Server{Addr: ":" + cfg.Port, Handler: router, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal().Err(err).Msg("listen failed")
		}
	}()
	log.Info().Str("port", cfg.Port).Msg("server started")

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	shutdownCtx, c := context.WithTimeout(context.Background(), 10*time.Second)
	defer c()
	return srv.Shutdown(shutdownCtx)
}

// mustVerifier builds the primary verifier (used by MultiAudience). On failure it
// returns nil; MultiAudience then relies on the extras and ultimately 401s.
func mustVerifier(ctx context.Context, cfg *config.Config) *auth.Verifier {
	v, err := auth.NewVerifier(ctx, cfg.Auth)
	if err != nil {
		log.Error().Err(err).Msg("billing: primary verifier init failed — gated routes will 401")
		return nil
	}
	return v
}

// buildExtraVerifiers builds one verifier per extra accepted audience (the public
// billing-web/MCP host), same issuer as the primary.
func buildExtraVerifiers(ctx context.Context, cfg *config.Config) []*auth.Verifier {
	var out []*auth.Verifier
	for _, aud := range cfg.ExtraAcceptedAudiences {
		v, err := auth.NewVerifier(ctx, auth.VerifierConfig{Issuer: cfg.Auth.Issuer, Audience: aud})
		if err != nil {
			log.Warn().Str("audience", aud).Err(err).Msg("billing: extra verifier init failed (skipped)")
			continue
		}
		out = append(out, v)
	}
	return out
}
