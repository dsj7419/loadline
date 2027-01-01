package install

import (
	"github.com/dsj7419/loadline/internal/jsonedit"
)

// ReplaceToken rewrites env.OTEL_EXPORTER_OTLP_LOGS_HEADERS from the header
// Loadline writes with oldToken to the one for newToken, and nothing else,
// keeping the file's other bytes, line endings and any byte-order mark. It
// reports whether it changed anything: false when the header is missing or is
// any other. Settings that cannot be edited are ErrInvalidSettings.
func ReplaceToken(settings []byte, oldToken, newToken string) ([]byte, bool, error) {
	doc, err := parseSettings(settings)
	if err != nil {
		return nil, false, err
	}
	if headers := doc.Get("env").Get(headersKey); headers.Str != headerPrefix+oldToken {
		return settings, false, nil
	}
	if err := doc.Set("env."+headersKey, []byte(jsonedit.Quote(headerPrefix+newToken))); err != nil {
		return nil, false, err
	}
	return doc.Bytes(), true, nil
}
