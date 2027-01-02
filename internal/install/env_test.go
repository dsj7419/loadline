package install_test

import (
	"testing"

	"github.com/dsj7419/loadline/internal/install"
)

func TestMaskToken(t *testing.T) {
	tests := map[string]string{ //nolint:gosec // G101: made-up tokens that MaskToken must hide
		`"OTEL_EXPORTER_OTLP_LOGS_HEADERS": "x-loadline-token=0123abcd"`:   `"OTEL_EXPORTER_OTLP_LOGS_HEADERS": "x-loadline-token=****"`,
		"[\"x-loadline-token=aa\",\n\"x-loadline-token=bb\"]":              "[\"x-loadline-token=****\",\n\"x-loadline-token=****\"]",
		`"OTEL_EXPORTER_OTLP_LOGS_HEADERS": "x-loadline-token=ab,other=1"`: `"OTEL_EXPORTER_OTLP_LOGS_HEADERS": "x-loadline-token=****,other=1"`,
		`"no\u0020token here"`: `"no\u0020token here"`,
		// Whatever the value holds, all of it is masked.
		`"x-loadline-token=ab\"cdAef\\gh"`: `"x-loadline-token=****"`,
		`"x-loadline-token=ab cd	ef"`:      `"x-loadline-token=****"`,
		// JSON can write each character as an escape.
		`{"a":"x-loadline-token\u003dab","b":"\u003d"}`:                    `{"a":"x-loadline-token=****","b":"\u003d"}`,
		`"\u0078\u002D\u006Coadline-token\u003D\u0061b\u002cother\u003d1"`: `"x-loadline-token=****,other=1"`,
		`"say \"x-loadline-token\u003dab\""`:                               `"say \"x-loadline-token=****"`,
		`"x-loadline-token=ab\ncd"`:                                        `"x-loadline-token=****"`,
		// The name has no case in HTTP, and blanks do not count.
		`"other=1, X-Loadline-TOKEN\t= ab,more=2"`: `"other=1, X-Loadline-TOKEN\t= ****,more=2"`,
	}
	for in, want := range tests {
		if got := string(install.MaskToken([]byte(in))); got != want {
			t.Errorf("MaskToken(%q) = %q, want %q", in, got, want)
		}
	}
}
