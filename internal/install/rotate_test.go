package install_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/install"
)

// tokenPrefix is what stands before the ingest token in the value of the
// OpenTelemetry headers variable, as the README and the installed settings
// show it.
const tokenPrefix = "x-loadline-token="

// ReplaceToken rewrites the header value from the old token to the new one and
// leaves every other byte as it was, whatever the file's line endings or a
// byte-order mark.
func TestReplaceToken_ChangesOnlyTheHeaderValue(t *testing.T) {
	old := strings.Repeat("ab", 32)
	fresh := strings.Repeat("cd", 32)
	for name, settings := range map[string][]byte{
		"with CRLF and a BOM": []byte("\uFEFF{\r\n  \"model\": \"opus\",\r\n  \"env\": {\r\n" +
			"    \"OTEL_LOGS_EXPORTER\": \"otlp\",\r\n" +
			"    \"OTEL_EXPORTER_OTLP_LOGS_HEADERS\": \"" + tokenPrefix + old + "\"\r\n  }\r\n}\r\n"),
		"on one line": []byte(`{"env":{"OTEL_EXPORTER_OTLP_LOGS_HEADERS":"` + tokenPrefix + old + `"}}`),
	} {
		t.Run(name, func(t *testing.T) {
			out, changed, err := install.ReplaceToken(settings, old, fresh)
			if err != nil || !changed {
				t.Fatalf("ReplaceToken = _, %v, %v; want it to change the header", changed, err)
			}
			want := bytes.Replace(settings, []byte(tokenPrefix+old), []byte(tokenPrefix+fresh), 1)
			if !bytes.Equal(out, want) {
				t.Errorf("ReplaceToken changed more than the token:\n got %q\nwant %q", out, want)
			}
			if bytes.Contains(out, []byte(tokenPrefix+old)) {
				t.Errorf("the old token is still in %q", out)
			}
		})
	}
}

// ReplaceToken changes nothing when the header holds another token, or no
// Loadline header at all: only the installation whose token is old is rotated.
func TestReplaceToken_LeavesAnotherTokenOrNoneAlone(t *testing.T) {
	old := strings.Repeat("ab", 32)
	fresh := strings.Repeat("cd", 32)
	other := strings.Repeat("ef", 32)
	for name, settings := range map[string]string{
		"another token": `{"env":{"OTEL_EXPORTER_OTLP_LOGS_HEADERS":"` + tokenPrefix + other + `"}}`,
		"no header":     `{"model":"opus","env":{"FOO":"bar"}}`,
		"no env":        `{"model":"opus"}`,
	} {
		t.Run(name, func(t *testing.T) {
			out, changed, err := install.ReplaceToken([]byte(settings), old, fresh)
			if err != nil || changed || string(out) != settings {
				t.Errorf("ReplaceToken = %q, %v, %v; want %q left as it is", out, changed, err, settings)
			}
		})
	}
}

// Telemetry someone else configured carries no x-loadline-token header, so
// ReplaceToken leaves it, and the whole file, alone.
func TestReplaceToken_LeavesSomeoneElsesTelemetryAlone(t *testing.T) {
	old := strings.Repeat("ab", 32)
	fresh := strings.Repeat("cd", 32)
	settings := `{"env":{"OTEL_LOGS_EXPORTER":"otlp","OTEL_EXPORTER_OTLP_LOGS_HEADERS":"authorization=Bearer secret"}}`

	out, changed, err := install.ReplaceToken([]byte(settings), old, fresh)

	if err != nil || changed || string(out) != settings {
		t.Errorf("ReplaceToken touched someone else's telemetry: %q, %v, %v", out, changed, err)
	}
}
