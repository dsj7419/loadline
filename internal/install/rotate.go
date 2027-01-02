package install

import (
	"strings"

	"github.com/dsj7419/loadline/internal/jsonedit"
)

// ReplaceToken puts newToken in place of oldToken in the header that Loadline
// writes to env.OTEL_EXPORTER_OTLP_LOGS_HEADERS, and changes nothing else: it keeps
// the other headers there, and the file's other bytes, line endings and any
// byte-order mark. It reports whether it changed anything: false when no header
// there holds oldToken. Settings that cannot be edited are ErrInvalidSettings.
func ReplaceToken(settings []byte, oldToken, newToken string) ([]byte, bool, error) {
	doc, err := parseSettings(settings)
	if err != nil {
		return nil, false, err
	}
	headers, changed := strings.Split(doc.Get("env").Get(headersKey).Str, ","), false
	for i, header := range headers {
		if carries(header, oldToken) {
			headers[i], changed = strings.Replace(header, oldToken, newToken, 1), true
		}
	}
	if !changed {
		return settings, false, nil
	}
	if err := doc.Set("env."+headersKey, []byte(jsonedit.Quote(strings.Join(headers, ",")))); err != nil {
		return nil, false, err
	}
	return doc.Bytes(), true, nil
}
