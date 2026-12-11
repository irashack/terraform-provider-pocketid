//go:build acc
// +build acc

package provider_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/irashack/terraform-provider-pocketid/internal/client"
)

type testAccAppConfigVariable struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

func testAccAppConfig(t *testing.T) map[string]string {
	t.Helper()
	var vars []testAccAppConfigVariable
	status, err := testAccAPI(http.MethodGet, "/api/admin/application-configuration", nil, &vars)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status)
	config := make(map[string]string, len(vars))
	for _, v := range vars {
		config[v.Key] = v.Value
	}
	return config
}

func testAccPutAppConfig(t *testing.T, config map[string]string) int {
	t.Helper()
	status, err := testAccAPI(http.MethodPut, "/api/admin/application-configuration", config, nil)
	require.NoError(t, err)
	return status
}

// The plan-time rules of pocketid_application_config are Pocket ID's own:
// every value the provider refuses (other than session durations below one
// minute, refused deliberately) is refused by the server too, a boundary
// value it accepts is accepted by the server, and an empty value for a key
// with a non-empty default is stored as that default, which is why the
// provider refuses it. Values are sent through the API directly, one key
// changed at a time, and the original configuration is restored.
func TestAccAPI_applicationConfigRules(t *testing.T) {
	testAccPreCheck(t)
	original := testAccAppConfig(t)
	t.Cleanup(func() {
		if status := testAccPutAppConfig(t, original); status != http.StatusOK {
			t.Errorf("restoring the application configuration returned HTTP %d", status)
		}
	})
	with := func(key, value string) map[string]string {
		config := make(map[string]string, len(original))
		for k, v := range original {
			config[k] = v
		}
		config[key] = value
		return config
	}

	refused := []struct{ key, value string }{
		{"appName", ""},
		{"appName", strings.Repeat("é", 31)},
		{"sessionDuration", ""},
		{"sessionDuration", "1.5"},
		{"sessionDuration", "sixty"},
		{"homePageUrl", ""},
		{"emailsVerified", "True"},
		{"emailsVerified", "1"},
		{"allowUserSignups", "withtoken"},
		{"signupDefaultUserGroupIDs", "null"},
		{"signupDefaultUserGroupIDs", "[1]"},
		{"signupDefaultCustomClaims", `{"department":"it"}`},
		{"signupDefaultCustomClaims", `[{"key":"department"}]`},
		{"signupDefaultCustomClaims", `[{"key":"department","value":1}]`},
		{"cimdUrlAllowlist", `["javascript:alert(1)"]`},
		{"cimdUrlAllowlist", `["example.com/client.json"]`},
		{"cimdUrlAllowlist", "null"},
		{"smtpFrom", "Pocket ID <no-reply@example.com>"},
		{"smtpFrom", "no-reply"},
		{"smtpTls", "STARTTLS"},
		{"smtpTls", ""},
		{"webauthnUserVerification", "discouraged"},
		{"webauthnAuthenticatorAttachment", "roaming"},
		{"ldapSoftDeleteUsers", ""},
	}
	if !testAccServerAtLeast(t, "3.0.0") {
		// URLs that net/url parses but that do not compile as URL patterns;
		// Pocket ID 3 accepts them.
		refused = append(refused,
			struct{ key, value string }{"cimdUrlAllowlist", `["https://example(.com/"]`},
			struct{ key, value string }{"cimdUrlAllowlist", `["https://example.com/(client"]`},
			struct{ key, value string }{"cimdUrlAllowlist", `["https://example.com/{client"]`},
		)
	}
	if testAccServerAtLeast(t, "3.0.0") {
		refused = append(refused,
			struct{ key, value string }{"smtpEnabled", "1"},
			struct{ key, value string }{"emailLoginCodes", "always"},
			struct{ key, value string }{"emailVerification", "true"},
			struct{ key, value string }{"emailVerification", ""},
			// Every mode but "disabled" needs SMTP, which the fixture lacks.
			struct{ key, value string }{"emailVerification", "optional"},
			struct{ key, value string }{"emailLoginCodes", "enabled"},
		)
	} else if testAccServerAtLeast(t, "2.17.0") {
		refused = append(refused, struct{ key, value string }{"autoCreateOidcClientSecret", ""})
	}
	switch {
	case testAccServerAtLeast(t, "3.0.0"):
	case testAccServerAtLeast(t, "2.19.0"):
		refused = append(refused,
			struct{ key, value string }{"emailLoginNotificationMode", "true"},
			struct{ key, value string }{"emailLoginNotificationMode", "Always"},
			struct{ key, value string }{"emailLoginNotificationMode", ""},
			struct{ key, value string }{"emailVerification", "true"},
			struct{ key, value string }{"emailVerification", ""},
			// "required" needs an SMTP host and sender, which the fixture lacks.
			struct{ key, value string }{"emailVerification", "required"},
		)
	default:
		refused = append(refused,
			struct{ key, value string }{"emailLoginNotificationEnabled", "browserRecognition"},
			struct{ key, value string }{"emailVerificationEnabled", "optional"},
		)
	}
	for _, tc := range refused {
		assert.Equal(t, http.StatusBadRequest, testAccPutAppConfig(t, with(tc.key, tc.value)), "%s = %q", tc.key, tc.value)
	}
	assert.Equal(t, original, testAccAppConfig(t), "a refused update changed the configuration")

	accepted := []struct{ key, value string }{
		{"appName", strings.Repeat("é", 30)},
		{"sessionDuration", "+61"},
		{"signupDefaultCustomClaims", `[{"key":"department","value":"it"}]`},
		{"cimdUrlAllowlist", `["https://*.example.com/*", "*"]`},
		{"cimdUrlAllowlist", `["https://[::1]:*/client.json", "https://example.com/a:b/**"]`},
		{"smtpFrom", "no-reply@example.com"},
		{"smtpHost", ""},
	}
	for _, tc := range accepted {
		require.Equal(t, http.StatusOK, testAccPutAppConfig(t, with(tc.key, tc.value)), "%s = %q", tc.key, tc.value)
		assert.Equal(t, tc.value, testAccAppConfig(t)[tc.key], "%s is stored as sent", tc.key)
	}

	resets := map[string]string{
		"signupDefaultUserGroupIDs":    "[]",
		"signupDefaultCustomClaims":    "[]",
		"cimdUrlAllowlist":             "[]",
		"ldapUserSearchFilter":         "(objectClass=person)",
		"ldapUserGroupSearchFilter":    "(objectClass=groupOfNames)",
		"ldapAttributeUserDisplayName": "cn",
		"ldapAttributeGroupMember":     "member",
	}
	if !testAccServerAtLeast(t, "3.0.0") {
		resets["accentColor"] = "default"
	}
	for key, defaultValue := range resets {
		require.Equal(t, http.StatusOK, testAccPutAppConfig(t, with(key, "")), key)
		assert.Equal(t, defaultValue, testAccAppConfig(t)[key], "an empty %s is stored as its default", key)
	}

	// An omitted or empty password clears it: an update that does not send
	// the current password back loses it. This is why the provider sends the
	// server's current password when a write-only input's version did not
	// change.
	// Pocket ID 3 reports a set password as client.RedactedSecret, and
	// keeps it when that is sent back.
	stored := func(key string) string {
		if testAccServerAtLeast(t, "3.0.0") {
			return client.RedactedSecret
		}
		return "tf-acc-synthetic-" + key
	}
	for _, key := range []string{"smtpPassword", "ldapBindPassword"} {
		require.Equal(t, http.StatusOK, testAccPutAppConfig(t, with(key, "tf-acc-synthetic-"+key)), key)
		require.Equal(t, stored(key), testAccAppConfig(t)[key])
		if testAccServerAtLeast(t, "3.0.0") {
			require.Equal(t, http.StatusOK, testAccPutAppConfig(t, with(key, client.RedactedSecret)), key)
			assert.Equal(t, client.RedactedSecret, testAccAppConfig(t)[key], "a redacted %s sent back is kept", key)
		}
		omitted := with(key, "")
		delete(omitted, key)
		require.Equal(t, http.StatusOK, testAccPutAppConfig(t, omitted), key)
		assert.Equal(t, "", testAccAppConfig(t)[key], "an omitted %s is cleared", key)
		require.Equal(t, http.StatusOK, testAccPutAppConfig(t, with(key, "tf-acc-synthetic-"+key)), key)
		require.Equal(t, http.StatusOK, testAccPutAppConfig(t, with(key, "")), key)
		assert.Equal(t, "", testAccAppConfig(t)[key], "an empty %s is cleared", key)
	}

	// Pocket ID 2.19.0 replaced the boolean e-mail toggles with modes: a
	// server reports, and requires, only the keys of its release.
	if testAccServerAtLeast(t, "3.0.0") {
		for _, key := range []string{"emailLoginNotificationMode", "emailLoginNotificationEnabled", "emailVerificationEnabled",
			"accentColor", "disableAnimations", "autoCreateOidcClientSecret", "emailOneTimeAccessAsAdminEnabled",
			"emailOneTimeAccessAsUnauthenticatedEnabled", "emailApiKeyExpirationEnabled"} {
			assert.NotContains(t, original, key)
		}
		for _, key := range []string{"smtpEnabled", "emailLoginCodes", "emailVerification", "autoCreateClientSecret"} {
			assert.Contains(t, original, key)
		}
	} else if testAccServerAtLeast(t, "2.19.0") {
		for _, mode := range []string{"disabled", "always", "ipAndUserAgent", "browserRecognition"} {
			require.Equal(t, http.StatusOK, testAccPutAppConfig(t, with("emailLoginNotificationMode", mode)), mode)
			assert.Equal(t, mode, testAccAppConfig(t)["emailLoginNotificationMode"])
		}
		for _, mode := range []string{"disabled", "optional"} {
			require.Equal(t, http.StatusOK, testAccPutAppConfig(t, with("emailVerification", mode)), mode)
			assert.Equal(t, mode, testAccAppConfig(t)["emailVerification"])
		}
		for _, key := range []string{"emailLoginNotificationEnabled", "emailVerificationEnabled"} {
			assert.NotContains(t, original, key)
		}
	} else {
		for _, key := range []string{"emailLoginNotificationMode", "emailVerification"} {
			assert.NotContains(t, original, key)
		}
	}

	// Pocket ID 2.17.0 added autoCreateOidcClientSecret; older servers do
	// not report it.
	_, reported := original["autoCreateOidcClientSecret"]
	assert.Equal(t, testAccServerAtLeast(t, "2.17.0") && !testAccServerAtLeast(t, "3.0.0"), reported)
}
