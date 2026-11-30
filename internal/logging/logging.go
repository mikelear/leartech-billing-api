// Package logging wires the leartech structured-logging standard into the
// Go service template.
//
// Per Hub/status/structured-logging-standard.md, every leartech service
// summary:
//
//  1. Emit pure-JSON one-line records in-cluster, using a fixed
//     snake_case field vocabulary — `msg`, `level`, `ts`, `service`,
//     plus context fields (`tenant`, `event_id`, `run_id`, `plan`,
//     `step`, `loop_hop`, `pr`, `repo`, `phase`).
//  2. Be env-toggled via `LOG_FORMAT` — `json` in-cluster (chart
//     default) and `console` for local dev so `go run ./...` stays
//     legible in a terminal.
//  3. Keep Loki stream labels low-cardinality. High-cardinality fields
//     (`event_id`, `plan`, `run_id`, `pr`) live inside the JSON body
//     and are queried via `| json | field=…` — NEVER promoted to
//     stream labels.
//
// This package renders (1) + (2). Consumers of the template inherit
// the wiring automatically; new services set `LOG_FORMAT=json` in the
// chart's deployment env (which the template already does) and the
// logger emits standards-compliant records from the first commit.
package logging

import (
	"io"
	"os"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// Format is the accepted LOG_FORMAT value set.
type Format string

const (
	// FormatJSON is one-record-per-line JSON — the in-cluster default.
	FormatJSON Format = "json"

	// FormatConsole is zerolog's coloured ConsoleWriter — the local-dev
	// default.
	FormatConsole Format = "console"
)

// ParseFormat normalises a LOG_FORMAT env / config value. Unknown or
// empty values fall back to FormatConsole (safe: humans read them,
// machines don't). Exported so callers holding a Config.LogFormat
// string can reuse the same normalisation the env-driven entry point
// uses — keeps behaviour uniform across all Init call-sites.
func ParseFormat(raw string) Format {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "json":
		return FormatJSON
	case "console", "":
		return FormatConsole
	default:
		return FormatConsole
	}
}

// parseFormat is the unexported alias retained for the existing tests
// that key off the lower-case name. New code should call ParseFormat.
func parseFormat(raw string) Format { return ParseFormat(raw) }

// Init configures the zerolog global logger per the leartech
// structured-logging standard.
//
// It sets the JSON field names (`ts`, `msg`, `level`) that Loki's
// `| json` stage keys off, selects the encoder based on `format`, and
// stamps `service` onto the root logger so every record carries the
// producing service's identity without callers having to remember.
//
// Returns the configured logger for callers that want to hold a
// reference; the global `log.Logger` is also updated so package-level
// `log.Info()...` works out of the box.
func Init(format Format, service, version, cluster string) zerolog.Logger {
	// Standard field vocabulary — snake_case, matching every other
	// leartech service so Loki queries can be uniform.
	zerolog.TimestampFieldName = "ts"
	zerolog.MessageFieldName = "msg"
	zerolog.LevelFieldName = "level"
	// RFC3339Nano is the wire format Loki + Grafana display natively.
	zerolog.TimeFieldFormat = time.RFC3339Nano

	var w io.Writer = os.Stderr
	if format == FormatConsole {
		w = zerolog.ConsoleWriter{Out: os.Stderr, TimeFormat: time.RFC3339}
	}

	logger := zerolog.New(w).
		With().
		Timestamp().
		Str("service", service).
		Str("version", version).
		Str("cluster", cluster).
		Logger()

	log.Logger = logger
	return logger
}

// InitFromEnv is the convenience one-liner used by main() — reads the
// LOG_FORMAT env var, applies the standard, and returns the logger.
func InitFromEnv(service, version, cluster string) zerolog.Logger {
	return Init(parseFormat(os.Getenv("LOG_FORMAT")), service, version, cluster)
}
