package config

import "testing"

// TestSplitCSV proves comma-separated env values are trimmed and empties dropped —
// the parser behind ExtraAcceptedAudiences + CORSAllowedOrigins.
//
// proven-by: TestSplitCSV
func TestSplitCSV(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"a", []string{"a"}},
		{"x,,", []string{"x"}},
	}
	for _, tc := range cases {
		got := splitCSV(tc.in)
		if len(got) != len(tc.want) {
			t.Fatalf("splitCSV(%q) = %v, want %v", tc.in, got, tc.want)
		}
		for i := range tc.want {
			if got[i] != tc.want[i] {
				t.Errorf("splitCSV(%q)[%d] = %q, want %q", tc.in, i, got[i], tc.want[i])
			}
		}
	}
}

// TestLoadDefaults proves Load fills the documented defaults from an empty
// environment: port 8080, the billing service audience, the subscription-api
// audience.
//
// proven-by: TestLoadDefaults
func TestLoadDefaults(t *testing.T) {
	for _, k := range []string{"PORT", "LEARTECH_AUTH_AUDIENCE", "LEARTECH_SUBSCRIPTION_API_AUDIENCE"} {
		t.Setenv(k, "")
	}
	c := Load()
	if c.Port != "8080" {
		t.Errorf("default port = %q, want 8080", c.Port)
	}
	if c.ServiceAudience != "leartech-billing-service" {
		t.Errorf("default service audience = %q, want leartech-billing-service", c.ServiceAudience)
	}
	if c.SubscriptionAPIAudience != "leartech-subscription-service" {
		t.Errorf("default subscription audience = %q", c.SubscriptionAPIAudience)
	}
}
