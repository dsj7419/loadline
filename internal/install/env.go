package install

import (
	"regexp"
	"strings"

	"github.com/tidwall/gjson"

	"github.com/dsj7419/loadline/internal/jsonedit"
	"github.com/dsj7419/loadline/internal/wire"
)

const (
	// headersKey carries the ingest token, and its value is how Loadline
	// tells its OpenTelemetry settings from anyone else's.
	headersKey  = "OTEL_EXPORTER_OTLP_LOGS_HEADERS"
	maskedToken = "****"
)

// headerPrefix stands before the token where Loadline writes it.
var headerPrefix = wire.OTLPHeaderPrefix()

// tokenHeader matches the header that carries the token, in a list of headers as
// headersKey holds one: up to the comma before the next, whatever characters the
// token holds. Its name has no case in HTTP, and blanks around that do not count.
var tokenHeader = regexp.MustCompile(`(?i)(\s*` + regexp.QuoteMeta(wire.TokenHeader) + `\s*=\s*)[^,]*`)

// envVar is an environment variable install sets in the env object.
type envVar struct {
	key   string
	value string
}

// telemetryEnv is the OpenTelemetry setup that sends Claude Code's api_request
// log events to the ingest endpoint every 5 s. Metrics stay off, and so does
// every OTEL_LOG_* switch that would add prompts, tool details or other
// content to the events.
func telemetryEnv(port int, token string) []envVar {
	return []envVar{
		{key: "CLAUDE_CODE_ENABLE_TELEMETRY", value: "1"},
		{key: "OTEL_LOGS_EXPORTER", value: "otlp"},
		{key: "OTEL_EXPORTER_OTLP_LOGS_PROTOCOL", value: "http/json"},
		{key: "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT", value: wire.BaseURL(port) + wire.LogsPath},
		{key: headersKey, value: headerPrefix + token},
		{key: "OTEL_LOGS_EXPORT_INTERVAL", value: "5000"},
		{key: "OTEL_METRICS_EXPORTER", value: "none"},
	}
}

// ownsTelemetry reports whether the OpenTelemetry settings in env are
// Loadline's.
func ownsTelemetry(env gjson.Result) bool {
	at := tokenHeader.FindStringIndex(env.Get(headersKey).Str)
	return at != nil && at[0] == 0
}

// telemetryKeys lists the keys in env that configure Claude Code's telemetry.
// Windows treats environment variable names without regard to case, so
// neither does this.
func telemetryKeys(env gjson.Result) []string {
	var keys []string
	env.ForEach(func(key, _ gjson.Result) bool {
		name := strings.ToUpper(key.Str)
		if strings.HasPrefix(name, "OTEL_") || name == "CLAUDE_CODE_ENABLE_TELEMETRY" {
			keys = append(keys, key.Str)
		}
		return true
	})
	return keys
}

// stringPattern matches a string of a JSON document, a key or a value.
var stringPattern = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)

// MaskToken replaces the value of every ingest token header in settings, which
// are valid JSON, with ****, so that they can be shown without revealing it. It
// reads each string as the edits do, since JSON can spell any character as an
// escape.
func MaskToken(settings []byte) []byte {
	return stringPattern.ReplaceAllFunc(settings, func(literal []byte) []byte {
		held := decodeString(string(literal))
		masked := maskHeader(held)
		if masked == held {
			return literal
		}
		return []byte(jsonedit.Quote(masked))
	})
}

// maskHeader is MaskToken for what one string holds.
func maskHeader(held string) string {
	return tokenHeader.ReplaceAllString(held, "${1}"+maskedToken)
}
