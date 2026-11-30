// Package logging wires the leartech structured-logging standard into the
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
	FormatConsole Format = "console"
)

// ParseFormat normalises a LOG_FORMAT env / config value. Unknown or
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
func parseFormat(raw string) Format { return ParseFormat(raw) }

// Init configures the zerolog global logger per the leartech
func Init(format Format, service, version, cluster string) zerolog.Logger {
	// Standard field vocabulary — snake_case, matching every other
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
func InitFromEnv(service, version, cluster string) zerolog.Logger {
	return Init(parseFormat(os.Getenv("LOG_FORMAT")), service, version, cluster)
}
