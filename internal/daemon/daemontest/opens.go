package daemontest

import (
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/dsj7419/loadline/internal/browser"
)

// Opens records the dashboards the code under test opens.
type Opens struct {
	// Fail, when set, is the error every open returns.
	Fail error

	mu       sync.Mutex
	urls     []string
	browsers []browser.Browser
}

// Open takes the place of browser.Open.
func (o *Opens) Open(url string, chosen browser.Browser) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.urls = append(o.urls, url)
	o.browsers = append(o.browsers, chosen)
	return o.Fail
}

// Opened returns the URLs opened so far, in order, and the browser of each.
func (o *Opens) Opened() ([]string, []browser.Browser) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.urls), slices.Clone(o.browsers)
}

// Count returns how many dashboards were opened so far.
func (o *Opens) Count() int {
	urls, _ := o.Opened()
	return len(urls)
}

// SignIn opens loginURL as a browser would, and fails unless it signs in:
// a redirect to the dashboard with its cookie.
func SignIn(t *testing.T, loginURL string) {
	t.Helper()
	client := &http.Client{
		Transport:     &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, loginURL, http.NoBody)
	if err != nil {
		t.Fatalf("new request for %s: %v", loginURL, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", loginURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	signedIn := false
	for _, cookie := range resp.Cookies() {
		signedIn = signedIn || cookie.Name == "loadline_ui" && cookie.Value != ""
	}
	if resp.StatusCode != http.StatusSeeOther || !signedIn {
		t.Errorf("GET %s = %d with cookies %v, want a redirect that signs the browser in", loginURL, resp.StatusCode, resp.Cookies())
	}
}
