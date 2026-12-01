// Package config loads 12-factor runtime configuration via env. No config files
// baked into the image, per the golden standard.
package config

import (
	"os"
	"strings"

	"github.com/mikelear/leartech-go-common/pkg/auth"
)

// Config is the runtime configuration.
type Config struct {
	Port      string
	ClusterID string
	LogFormat string

	// DatabaseURL is the Postgres DSN. Empty = shell/dev mode (no DB), so the
	// router builds and /health answers without a database.
	DatabaseURL string

	// Auth is the go-common VERIFIER config — inbound token validation only.
	// billing-api is a resource server for the billing MCP/web AND an s2s caller
	// of subscription-api (dual-role), but inbound is verify-only: Issuer + Audience.
	Auth auth.VerifierConfig

	// ExtraAcceptedAudiences lets the gated routes additively accept a token
	// audienced to the public billing-web/MCP host: this estate's OSS Hydra has no
	// RFC 8693, so a web/DCR caller's token is audienced to the host, not to this
	// service. The scope + tenant-fence stays the authority. Set in sp-infra.
	ExtraAcceptedAudiences []string

	// CORSAllowedOrigins — exact-match allow-list; empty = closed (no CORS). The
	// billing-web SPA origin goes here.
	CORSAllowedOrigins []string

	// Subscription-api s2s (outbound) — billing-api calls assign_plan on a paid
	// order. Optional; when unset the subscription client is a no-op (dev/preview).
	SubscriptionClientID     string
	SubscriptionClientSecret string
	HydraPublicURL           string // token endpoint for the s2s mint
	ServiceAudience          string // this service's own audience (s2s token iss side)
	SubscriptionAPIURL       string // subscription-api base URL
	SubscriptionAPIAudience  string // the audience subscription-api enforces

	// Maestro announce (outbound) — billing-api emits billing.order.paid. Optional;
	// unset = no event emitted (orders still complete). Reuses the subscription s2s
	// client credentials; the announce audience is Maestro's.
	MaestroBaseURL  string
	MaestroAudience string

	// Payment provider (PSP) selection + Stripe credentials. Provider defaults to
	// "mock"; "stripe" requires the secret key (and webhook secret for async confirm).
	PaymentProvider     string
	StripeSecretKey     string
	StripeWebhookSecret string
}

// Load reads the environment and returns a populated Config.
func Load() *Config {
	return &Config{
		Port:      def(os.Getenv("PORT"), "8080"),
		ClusterID: os.Getenv("CLUSTER_ID"),
		LogFormat: def(os.Getenv("LOG_FORMAT"), "console"),

		DatabaseURL: os.Getenv("DATABASE_URL"),

		Auth: auth.VerifierConfig{
			Issuer:   os.Getenv("LEARTECH_AUTH_ISSUER"),
			Audience: os.Getenv("LEARTECH_AUTH_AUDIENCE"),
		},
		ExtraAcceptedAudiences: splitCSV(os.Getenv("LEARTECH_AUTH_EXTRA_ACCEPTED_AUDIENCES")),
		CORSAllowedOrigins:     splitCSV(os.Getenv("LEARTECH_CORS_ALLOWED_ORIGINS")),

		SubscriptionClientID:     os.Getenv("LEARTECH_SUBSCRIPTION_CLIENT_ID"),
		SubscriptionClientSecret: os.Getenv("LEARTECH_SUBSCRIPTION_CLIENT_SECRET"),
		HydraPublicURL:           os.Getenv("LEARTECH_AUTH_HYDRA_PUBLIC_URL"),
		ServiceAudience:          def(os.Getenv("LEARTECH_AUTH_AUDIENCE"), "leartech-billing-service"),
		SubscriptionAPIURL:       os.Getenv("LEARTECH_SUBSCRIPTION_API_URL"),
		SubscriptionAPIAudience:  def(os.Getenv("LEARTECH_SUBSCRIPTION_API_AUDIENCE"), "leartech-subscription-service"),

		MaestroBaseURL:  os.Getenv("LEARTECH_MAESTRO_BASE_URL"),
		MaestroAudience: def(os.Getenv("LEARTECH_MAESTRO_AUDIENCE"), "leartech-maestro-service"),

		PaymentProvider:     def(os.Getenv("LEARTECH_PAYMENT_PROVIDER"), "mock"),
		StripeSecretKey:     os.Getenv("LEARTECH_STRIPE_SECRET_KEY"),
		StripeWebhookSecret: os.Getenv("LEARTECH_STRIPE_WEBHOOK_SECRET"),
	}
}

func def(v, d string) string {
	if v == "" {
		return d
	}
	return v
}

// splitCSV parses a comma-separated env value into a trimmed, non-empty slice.
func splitCSV(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
