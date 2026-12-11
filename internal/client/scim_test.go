package client_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/irashack/terraform-provider-pocketid/internal/client"
)

func TestClient_CreateScimServiceProvider(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "POST", r.Method)
		assert.Equal(t, "/api/admin/scim/service-provider", r.URL.Path)

		var req map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		assert.Equal(t, map[string]any{"endpoint": "https://scim.example.com/v2", "token": "secret-token",
			"clientId": "client-123", "skipCertVerify": true, "disabled": false}, req)

		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"33333333-3333-4333-8333-333333333333","endpoint":"https://scim.example.com/v2",`+
			`"hasToken":true,"skipCertVerify":true,"disabled":false,"lastSyncedAt":null,"createdAt":"2026-01-01T00:00:00Z"}`)
	}))
	defer server.Close()

	c, err := client.NewClient(server.URL, "test-token", false, 30)
	require.NoError(t, err)

	token := "secret-token"
	result, err := c.CreateScimServiceProvider(context.Background(), &client.ScimServiceProviderCreateRequest{
		Endpoint:       "https://scim.example.com/v2",
		Token:          &token,
		ClientID:       "client-123",
		SkipCertVerify: true,
	})
	require.NoError(t, err)
	assert.Equal(t, "33333333-3333-4333-8333-333333333333", result.ID)
	assert.True(t, result.HasToken)
	assert.True(t, result.SkipCertVerify)
	assert.Nil(t, result.LastSyncedAt)
}

func TestClient_GetClientScimServiceProvider(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "GET", r.Method)
		assert.Equal(t, "/api/admin/clients/client-123/scim-service-provider", r.URL.Path)

		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"33333333-3333-4333-8333-333333333333","endpoint":"https://scim.example.com/v2",`+
			`"hasToken":false,"skipCertVerify":false,"disabled":true,"createdAt":"2026-01-01T00:00:00Z"}`)
	}))
	defer server.Close()

	c, err := client.NewClient(server.URL, "test-token", false, 30)
	require.NoError(t, err)

	result, err := c.GetClientScimServiceProvider(context.Background(), "client-123")
	require.NoError(t, err)
	assert.Equal(t, "33333333-3333-4333-8333-333333333333", result.ID)
	assert.False(t, result.HasToken)
	assert.True(t, result.Disabled)
	assert.Equal(t, "https://scim.example.com/v2", result.Endpoint)
}

// An update without a token leaves the key out, which keeps the stored token;
// an empty one is sent, which removes it.
func TestClient_UpdateScimServiceProvider(t *testing.T) {
	var sent []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "PUT", r.Method)
		assert.Equal(t, "/api/admin/scim/service-provider/33333333-3333-4333-8333-333333333333", r.URL.Path)

		var req map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		sent = append(sent, req)

		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"33333333-3333-4333-8333-333333333333","endpoint":"https://scim.example.com/v2/updated","hasToken":true}`)
	}))
	defer server.Close()

	c, err := client.NewClient(server.URL, "test-token", false, 30)
	require.NoError(t, err)

	empty := ""
	for _, token := range []*string{nil, &empty} {
		result, err := c.UpdateScimServiceProvider(context.Background(), "33333333-3333-4333-8333-333333333333", &client.ScimServiceProviderCreateRequest{
			Endpoint: "https://scim.example.com/v2/updated",
			Token:    token,
			ClientID: "client-123",
		})
		require.NoError(t, err)
		assert.Equal(t, "https://scim.example.com/v2/updated", result.Endpoint)
	}
	require.Len(t, sent, 2)
	assert.NotContains(t, sent[0], "token")
	assert.Equal(t, "", sent[1]["token"])
	assert.Equal(t, "client-123", sent[1]["clientId"])
}

func TestClient_DeleteScimServiceProvider(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "DELETE", r.Method)
		assert.Equal(t, "/api/admin/scim/service-provider/33333333-3333-4333-8333-333333333333", r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	c, err := client.NewClient(server.URL, "test-token", false, 30)
	require.NoError(t, err)

	err = c.DeleteScimServiceProvider(context.Background(), "33333333-3333-4333-8333-333333333333")
	assert.NoError(t, err)
}

func TestClient_SyncScimServiceProvider(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		assert.Equal(t, "POST", r.Method)
		assert.Equal(t, "/api/admin/scim/service-provider/33333333-3333-4333-8333-333333333333/sync", r.URL.Path)
		assert.Equal(t, "test-token", r.Header.Get("X-API-Key"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		assert.Empty(t, body, "the sync takes no request body")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	c, err := client.NewClient(server.URL, "test-token", false, 30)
	require.NoError(t, err)

	require.NoError(t, c.SyncScimServiceProvider(context.Background(), "33333333-3333-4333-8333-333333333333"))
	assert.Equal(t, 1, requests)
}

// The sync is a POST: a failure, a rate limit or a server error is reported
// after one request, never retried.
func TestClient_SyncScimServiceProviderIsNeverRetried(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusTooManyRequests} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var requests int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(status)
			}))
			defer server.Close()

			c, err := client.NewClient(server.URL, "test-token", false, 30)
			require.NoError(t, err)

			err = c.SyncScimServiceProvider(context.Background(), "33333333-3333-4333-8333-333333333333")
			require.Error(t, err)
			assert.Equal(t, 1, requests)
		})
	}
}

func TestClient_SyncScimServiceProviderRefusesAnInvalidID(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests++ }))
	defer server.Close()
	c, err := client.NewClient(server.URL, "test-token", false, 30)
	require.NoError(t, err)

	for _, id := range []string{"", "not-a-uuid", "../scim/service-provider/x", "33333333-3333-4333-8333-333333333333/sync#"} {
		err := c.SyncScimServiceProvider(context.Background(), id)
		require.ErrorIs(t, err, client.ErrInvalidIdentifier, "id %q", id)
	}
	assert.Zero(t, requests)
}
