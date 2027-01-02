package install_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/install"
)

// tokenPrefix is what stands before the ingest token in the value of the
// OpenTelemetry headers variable, as the documentation and the installed settings
// show it.
const tokenPrefix = "x-loadline-token="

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

func TestReplaceToken_KeepsTheHeadersBesideTheToken(t *testing.T) {
	old := tokenPrefix + strings.Repeat("ab", 32)
	fresh := tokenPrefix + strings.Repeat("cd", 32)
	for headers, want := range map[string]string{
		old + ",team=red":                              fresh + ",team=red",
		old + " , team=red":                            fresh + " , team=red",
		"authorization=Bearer abc, " + old:             "authorization=Bearer abc, " + fresh,
		"X-Loadline-Token = " + old[len(tokenPrefix):]: "X-Loadline-Token = " + fresh[len(tokenPrefix):],
		"my-" + old + "," + old + "," + old + ",":      "my-" + old + "," + fresh + "," + fresh + ",",
	} {
		out, changed, err := install.ReplaceToken([]byte(`{"env":{"OTEL_EXPORTER_OTLP_LOGS_HEADERS":"`+headers+`"}}`), old[len(tokenPrefix):], fresh[len(tokenPrefix):])
		if want := `{"env":{"OTEL_EXPORTER_OTLP_LOGS_HEADERS":"` + want + `"}}`; err != nil || !changed || string(out) != want {
			t.Errorf("ReplaceToken = %s, %v, %v; want %s", out, changed, err, want)
		}
	}
}

func TestReplaceToken_LeavesAnotherTokenOrNoneAlone(t *testing.T) {
	old := strings.Repeat("ab", 32)
	fresh := strings.Repeat("cd", 32)
	other := strings.Repeat("ef", 32)
	for name, settings := range map[string]string{
		"another token":                               `{"env":{"OTEL_EXPORTER_OTLP_LOGS_HEADERS":"` + tokenPrefix + other + `"}}`,
		"a token that only begins like it":            `{"env":{"OTEL_EXPORTER_OTLP_LOGS_HEADERS":"` + tokenPrefix + old + `ef"}}`,
		"another token beside a header of the user's": `{"env":{"OTEL_EXPORTER_OTLP_LOGS_HEADERS":"` + tokenPrefix + other + `,team=red"}}`,
		"no header": `{"model":"opus","env":{"FOO":"bar"}}`,
		"no env":    `{"model":"opus"}`,
	} {
		t.Run(name, func(t *testing.T) {
			out, changed, err := install.ReplaceToken([]byte(settings), old, fresh)
			if err != nil || changed || string(out) != settings {
				t.Errorf("ReplaceToken = %q, %v, %v; want %q left as it is", out, changed, err, settings)
			}
		})
	}
}

func TestReplaceToken_LeavesSomeoneElsesTelemetryAlone(t *testing.T) {
	old := strings.Repeat("ab", 32)
	fresh := strings.Repeat("cd", 32)
	settings := `{"env":{"OTEL_LOGS_EXPORTER":"otlp","OTEL_EXPORTER_OTLP_LOGS_HEADERS":"authorization=Bearer secret"}}`

	out, changed, err := install.ReplaceToken([]byte(settings), old, fresh)

	if err != nil || changed || string(out) != settings {
		t.Errorf("ReplaceToken touched someone else's telemetry: %q, %v, %v", out, changed, err)
	}
}
