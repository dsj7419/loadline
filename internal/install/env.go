package install

import (
	"regexp"
	"slices"
	"strings"

	"github.com/tidwall/gjson"

	"github.com/dsj7419/loadline/internal/jsonedit"
	"github.com/dsj7419/loadline/internal/wire"
)

const (
	// headersKey carries the ingest token, and its value is how Loadline
	// tells its OpenTelemetry settings from anyone else's.
	headersKey  = "OTEL_EXPORTER_OTLP_LOGS_HEADERS"
	endpointKey = "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT"
	maskedToken = "****"
	// sharedHeaders is why a change to what headersKey belongs to is skipped.
	sharedHeaders = "it holds a header besides Loadline's, so the OpenTelemetry settings stay"
)

// tokenHeader matches the header that carries the token, in a list of headers as
// headersKey holds one: up to the comma before the next, whatever characters the
// token holds. Its name has no case in HTTP, and blanks around that do not count.
var tokenHeader = regexp.MustCompile(`(?i)(\s*` + regexp.QuoteMeta(wire.TokenHeader) + `\s*=\s*)[^,]*`)

// ingestEndpoint matches what telemetryEnv gives endpointKey, for whatever port.
var ingestEndpoint = regexp.MustCompile("^" + strings.Replace(regexp.QuoteMeta(wire.BaseURL(0)+wire.LogsPath), ":0", ":[0-9]+", 1) + "$")

// envVar is an environment variable install sets in the env object.
type envVar struct {
	key   string
	value string
	// needed says that the calls don't arrive at Loadline without it.
	needed bool
}

// telemetryEnv is the OpenTelemetry setup that sends Claude Code's api_request
// log events to the ingest endpoint every 5 s. Metrics stay off, and so does
// every OTEL_LOG_* switch that would add prompts, tool details or other
// content to the events.
func telemetryEnv(port int, token string) []envVar {
	return []envVar{
		{key: "CLAUDE_CODE_ENABLE_TELEMETRY", value: "1", needed: true},
		{key: "OTEL_LOGS_EXPORTER", value: "otlp", needed: true},
		{key: "OTEL_EXPORTER_OTLP_LOGS_PROTOCOL", value: "http/json", needed: true},
		{key: endpointKey, value: wire.BaseURL(port) + wire.LogsPath, needed: true},
		{key: headersKey, value: wire.OTLPHeaderPrefix() + token, needed: true},
		{key: "OTEL_LOGS_EXPORT_INTERVAL", value: "5000"},
		{key: "OTEL_METRICS_EXPORTER", value: "none"},
	}
}

// ownsTelemetry reports whether the OpenTelemetry settings in env are
// Loadline's. With a header of the user's beside the token they are not.
func ownsTelemetry(env gjson.Result) bool {
	own, others := headersIn(env)
	return len(own) > 0 && !others
}

// headersIn returns the headers in env that carry a token for Loadline, and
// whether there are others. An empty one, as a comma at the end leaves it, is none.
func headersIn(env gjson.Result) (own []string, others bool) {
	for header := range strings.SplitSeq(env.Get(headersKey).Str, ",") {
		if isTokenHeader(header) {
			own = append(own, header)
		} else if strings.TrimSpace(header) != "" {
			others = true
		}
	}
	return own, others
}

// isTokenHeader reports whether header, one of a list, is the one with the token.
func isTokenHeader(header string) bool {
	return header != "" && tokenHeader.FindString(header) == header
}

// carries reports whether header is the one with the token, and has this one.
func carries(header, token string) bool {
	_, held, _ := strings.Cut(header, "=")
	return isTokenHeader(header) && strings.TrimSpace(held) == token
}

// outOfDate says what in env keeps the calls from Loadline, where own are the
// headers with a token among those of the user's. What the user may well have
// chosen for a collector of their own, it leaves out.
func outOfDate(env gjson.Result, own []string, o Options) []string {
	var found []string
	for _, v := range telemetryEnv(o.Port, o.Token) {
		switch {
		case !v.needed:
			continue
		case v.key != headersKey:
			if env.Get(v.key).Str != v.value {
				found = append(found, v.key+" is not "+v.value)
			}
		case slices.ContainsFunc(own, func(header string) bool { return !carries(header, o.Token) }):
			found = append(found, "the token there is not the current one")
		}
	}
	return found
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
