//go:build acc
// +build acc

package datasources_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"
)

// b2AccAPI calls the fixture's API directly, as the fixture's admin. It sets
// up and inspects what a data source reads, independently of the provider's
// resources. Response bodies are decoded into out and never printed.
func b2AccAPI(t *testing.T, method, path string, body, out any) int {
	t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("encoding the request for %s %s: %v", method, path, err)
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequest(method, os.Getenv("POCKETID_BASE_URL")+path, reader)
	if err != nil {
		t.Fatalf("building %s %s: %v", method, path, err)
	}
	req.Header.Set("X-API-KEY", os.Getenv("POCKETID_API_TOKEN"))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed", method, path)
	}
	defer func() { _ = response.Body.Close() }()
	if out != nil && response.StatusCode < 300 {
		if err := json.NewDecoder(response.Body).Decode(out); err != nil {
			t.Fatalf("%s %s returned an unreadable body", method, path)
		}
	}
	return response.StatusCode
}

// b2AccCreate posts a new object, requires 201 and returns its ID. The object
// is deleted again when the test ends.
func b2AccCreate(t *testing.T, collection string, body any) string {
	t.Helper()
	var created struct {
		ID string `json:"id"`
	}
	if status := b2AccAPI(t, "POST", "/api/admin/"+collection, body, &created); status != http.StatusCreated || created.ID == "" {
		t.Fatalf("creating in %s answered %d", collection, status)
	}
	t.Cleanup(func() { b2AccAPI(t, "DELETE", fmt.Sprintf("/api/admin/%s/%s", collection, created.ID), nil, nil) })
	return created.ID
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
	if status, err := b2AccAPI(t, "GET", "/api/admin/application-configuration", nil, &config), error(nil); err != nil || status != http.StatusOK {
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
	if status, err := b2AccAPI(t, "PATCH", "/api/admin/application-configuration", map[string]string{"allowUserSignups": "withToken"}, nil), error(nil); err != nil || status != http.StatusOK {
		t.Fatalf("allowing signups with a token: HTTP %d %v", status, err)
	}
	t.Cleanup(func() {
		b2AccAPI(t, "PATCH", "/api/admin/application-configuration", map[string]string{"allowUserSignups": previous}, nil)
	})
}
