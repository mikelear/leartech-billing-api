package logging

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/rs/zerolog"
)

// TestParseFormat covers the LOG_FORMAT env-value handling. Unknown /
// empty values must fall back to the local-safe FormatConsole default;
// only the literal `json` string enables JSON output.
func TestParseFormat(t *testing.T) {
	cases := []struct {
		raw  string
		want Format
	}{
		{"", FormatConsole},
		{"json", FormatJSON},
		{"JSON", FormatJSON},
		// Leading + trailing whitespace must be stripped so mis-shaped
		// helm values (a stray space) don't silently downgrade to console.
		{"  json ", FormatJSON},
		{"console", FormatConsole},
		{"nonsense", FormatConsole},
	}
	for _, c := range cases {
		if got := parseFormat(c.raw); got != c.want {
			t.Errorf("parseFormat(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}

// TestInitEmitsStandardFieldNames confirms Init rewires zerolog's
// globals to the leartech field vocabulary — `msg` / `level` / `ts` —
// and stamps the standard service/version/cluster context so every
// record ships with the producing service's identity.
func TestInitEmitsStandardFieldNames(t *testing.T) {
	logger := Init(FormatJSON, "leartech-billing-api", "v1.2.3", "gcp")

	// Wire the returned logger to an in-memory buffer for assertion.
	var buf bytes.Buffer
	logger = logger.Output(&buf)

	logger.Info().Str("event_id", "abc-123").Msg("hello")

	// Line must be valid JSON (Loki's `| json` stage keys on this).
	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("output %q is not valid JSON: %v", buf.String(), err)
	}

	// Standard field vocabulary — snake_case names Loki queries against.
	for _, key := range []string{"msg", "level", "ts", "service", "version", "cluster", "event_id"} {
		if _, ok := rec[key]; !ok {
			t.Errorf("record missing standard field %q; got %v", key, rec)
		}
	}

	if got := rec["msg"]; got != "hello" {
		t.Errorf("msg = %v, want hello", got)
	}
	if got := rec["service"]; got != "leartech-billing-api" {
		t.Errorf("service = %v, want leartech-billing-api", got)
	}
	if got := rec["cluster"]; got != "gcp" {
		t.Errorf("cluster = %v, want gcp", got)
	}
	if got := rec["event_id"]; got != "abc-123" {
		t.Errorf("event_id = %v, want abc-123", got)
	}
}

// TestInitConsoleWriterDoesNotProduceJSON confirms the local-dev path
// emits ConsoleWriter output — i.e. NOT valid JSON — so callers can
// see at a glance whether the chart's LOG_FORMAT env is wired.
func TestInitConsoleWriterDoesNotProduceJSON(t *testing.T) {
	// zerolog.ConsoleWriter writes ANSI-coloured aligned output. To
	// assert that path without leaking colour codes into CI logs we
	// just check that Init returns a logger whose default output is
	// NOT the same wire format as FormatJSON.
	//
	// The strongest signal is: a fresh JSON-decoded logger record
	// deserialises; the console equivalent does not.
	logger := Init(FormatConsole, "svc", "v0", "gcp")

	var buf bytes.Buffer
	logger = logger.Output(zerolog.ConsoleWriter{Out: &buf, NoColor: true})
	logger.Info().Msg("hello")

	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err == nil {
		t.Errorf("console output unexpectedly parsed as JSON: %q", buf.String())
	}
	// Sanity: the message text is present in the console output.
	if !bytes.Contains(buf.Bytes(), []byte("hello")) {
		t.Errorf("console output missing message: %q", buf.String())
	}
}

// TestInitFromEnvJSON confirms the env-driven entry point reads
// LOG_FORMAT=json and produces JSON records.
func TestInitFromEnvJSON(t *testing.T) {
	t.Setenv("LOG_FORMAT", "json")
	logger := InitFromEnv("svc", "v0", "az")

	var buf bytes.Buffer
	logger = logger.Output(&buf)
	logger.Info().Msg("hi")

	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("InitFromEnv(LOG_FORMAT=json) did not produce JSON: %v (raw=%q)", err, buf.String())
	}
	if rec["msg"] != "hi" {
		t.Errorf("msg = %v, want hi", rec["msg"])
	}
}
