//go:build acc
// +build acc

package provider_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"

	"golang.org/x/mod/semver"

	"github.com/irashack/terraform-provider-pocketid/internal/client"
)

func testClient() (*client.Client, error) {
	return client.NewClient(
		os.Getenv("POCKETID_BASE_URL"),
		os.Getenv("POCKETID_API_TOKEN"),
		false,
		30,
	)
}

// testAccAPI calls the fixture's API directly. Response bodies are decoded
// into out and never printed.
func testAccAPI(method, path string, body, out any) (int, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequest(method, os.Getenv("POCKETID_BASE_URL")+path, reader)
	if err != nil {
		return 0, err
	}
	req.Header.Set("X-API-KEY", os.Getenv("POCKETID_API_TOKEN"))
	req.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("%s %s failed", method, path)
	}
	defer func() { _ = response.Body.Close() }()
	if out != nil && response.StatusCode < 300 {
		if err := json.NewDecoder(response.Body).Decode(out); err != nil {
			return response.StatusCode, fmt.Errorf("%s %s returned an unreadable body", method, path)
		}
	}
	return response.StatusCode, nil
}

// testAccServerAtLeast selects version-specific assertions. A missing or
// malformed POCKETID_TEST_VERSION fails the test: comparing it would read as
// "older" and silently skip the newer server's checks.
func testAccServerAtLeast(t *testing.T, version string) bool {
	t.Helper()
	running := "v" + os.Getenv("POCKETID_TEST_VERSION")
	if !semver.IsValid(running) {
		t.Fatalf("POCKETID_TEST_VERSION must be the fixture's Pocket ID version, got %q", os.Getenv("POCKETID_TEST_VERSION"))
	}
	return semver.Compare(running, "v"+version) >= 0
}

// testAccAllowTokenSignups lets the fixture create signup tokens: Pocket ID 3
// refuses them while user signups are disabled, its default. The previous
// setting is restored when the test ends.
func testAccAllowTokenSignups(t *testing.T) {
	t.Helper()
	var config []struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if status, err := testAccAPI("GET", "/api/admin/application-configuration", nil, &config); err != nil || status != http.StatusOK {
		t.Fatalf("reading the application configuration: HTTP %d %v", status, err)
	}
	previous := ""
	for _, item := range config {
		if item.Key == "allowUserSignups" {
			previous = item.Value
		}
	}
	if previous == "" {
		t.Fatal("the application configuration does not name allowUserSignups")
	}
	if status, err := testAccAPI("PATCH", "/api/admin/application-configuration", map[string]string{"allowUserSignups": "withToken"}, nil); err != nil || status != http.StatusOK {
		t.Fatalf("allowing signups with a token: HTTP %d %v", status, err)
	}
	t.Cleanup(func() {
		_, _ = testAccAPI("PATCH", "/api/admin/application-configuration", map[string]string{"allowUserSignups": previous}, nil)
	})
}
