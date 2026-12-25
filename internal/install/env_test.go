package install_test

import (
	"testing"

	"github.com/dsj7419/loadline/internal/install"
)

func TestMaskToken(t *testing.T) {
	tests := map[string]string{ //nolint:gosec // G101: made-up tokens that MaskToken must hide
		`"OTEL_EXPORTER_OTLP_LOGS_HEADERS": "x-loadline-token=0123abcd"`:   `"OTEL_EXPORTER_OTLP_LOGS_HEADERS": "x-loadline-token=****"`,
		`x-loadline-token=<created-on-install>`:                            `x-loadline-token=****`,
		"-x-loadline-token=aa\n+x-loadline-token=bb\n":                     "-x-loadline-token=****\n+x-loadline-token=****\n",
		`"OTEL_EXPORTER_OTLP_LOGS_HEADERS": "x-loadline-token=ab,other=1"`: `"OTEL_EXPORTER_OTLP_LOGS_HEADERS": "x-loadline-token=****,other=1"`,
		`no token here`: `no token here`,
		// Whatever the value holds, all of it is masked.
		`"x-loadline-token=ab\"cdAef\\gh"`:  `"x-loadline-token=****"`,
		`"x-loadline-token=ab cd	ef"`:       `"x-loadline-token=****"`,
		"x-loadline-token=ab cd\nnext line": "x-loadline-token=****\nnext line",
	}
	for in, want := range tests {
		if got := string(install.MaskToken([]byte(in))); got != want {
			t.Errorf("MaskToken(%q) = %q, want %q", in, got, want)
		}
	}
}
