//go:build acc
// +build acc

package provider_test

import (
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/irashack/terraform-provider-pocketid/internal/client"
)

func testAccSettingsConfig(name, attributes string) string {
	return testAccProviderConfig() + fmt.Sprintf(`
resource "pocketid_client" "test" {
  name          = %q
  callback_urls = ["https://example.invalid/callback"]
%s}
`, name, attributes)
}

// testAccCheckServerSettings compares the client's optional settings on the
// server.
func testAccCheckServerSettings(notes string, skip bool, access, refresh int64) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		var got struct {
			Notes       string `json:"notes"`
			SkipConsent bool   `json:"skipConsent"`
			Access      int64  `json:"accessTokenDurationMinutes"`
			Refresh     int64  `json:"refreshTokenDurationMinutes"`
		}
		id := s.RootModule().Resources["pocketid_client.test"].Primary.ID
		if status, err := testAccAPI("GET", "/api/admin/clients/"+id, nil, &got); err != nil || status != http.StatusOK {
			return fmt.Errorf("client read failed: HTTP %d %v", status, err)
		}
		if got.Notes != notes || got.SkipConsent != skip || got.Access != access || got.Refresh != refresh {
			return fmt.Errorf("server settings are %+v", got)
		}
		return nil
	}
}

// notes, skip_consent and the token lifetimes are unmanaged unless set:
// omitted, the server's values (also ones set in the admin UI) are kept and
// shown; set, they are authoritative.
func TestAccResourceClient_unmanagedUnlessSet(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-settings")
	var id string
	empty := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccSettingsConfig(name, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("pocketid_client.test", "notes", ""),
					resource.TestCheckResourceAttr("pocketid_client.test", "description", ""),
					resource.TestCheckResourceAttr("pocketid_client.test", "disabled", "false"),
					resource.TestCheckResourceAttr("pocketid_client.test", "device_code_enabled", "true"),
					resource.TestCheckResourceAttr("pocketid_client.test", "token_signing_alg", ""),
					resource.TestCheckResourceAttr("pocketid_client.test", "skip_consent", "false"),
					resource.TestCheckResourceAttr("pocketid_client.test", "access_token_duration_minutes", "60"),
					resource.TestCheckResourceAttr("pocketid_client.test", "refresh_token_duration_minutes", "43200"),
					resource.TestCheckResourceAttr("pocketid_client.test", "client_type", "standard"),
					resource.TestCheckResourceAttr("pocketid_client.test", "has_dark_logo", "false"),
					resource.TestCheckResourceAttr("pocketid_client.test", "pkce_supported", "false"),
					func(s *terraform.State) error {
						id = s.RootModule().Resources["pocketid_client.test"].Primary.ID
						return nil
					},
				),
			},
			{
				PreConfig: func() {
					if err := testAccModifyClient(id, func(req *client.OIDCClientCreateRequest) {
						req.Notes, req.SkipConsent = "from the admin UI", true
						req.AccessTokenDurationMinutes, req.RefreshTokenDurationMinutes = 15, 120
					}); err != nil {
						t.Fatalf("changing settings outside Terraform: %v", err)
					}
				},
				Config: testAccSettingsConfig(name+"-renamed", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCheckServerSettings("from the admin UI", true, 15, 120),
					resource.TestCheckResourceAttr("pocketid_client.test", "notes", "from the admin UI"),
					resource.TestCheckResourceAttr("pocketid_client.test", "access_token_duration_minutes", "15"),
				),
			},
			{
				Config: testAccSettingsConfig(name, "  notes = \"managed\"\n  skip_consent = false\n  access_token_duration_minutes = 30\n  refresh_token_duration_minutes = 600\n"),
				Check:  testAccCheckServerSettings("managed", false, 30, 600),
			},
			{ResourceName: "pocketid_client.test", ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"client_secret"}},
			{Config: testAccSettingsConfig(name, ""), ConfigPlanChecks: empty},
			{
				Config: testAccSettingsConfig(name, "  notes = \"\"\n"),
				Check:  testAccCheckServerSettings("", false, 30, 600),
			},
		},
	})
}

func TestAccResourceClient_tokenDurationValidation(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      testAccSettingsConfig("duration", "  access_token_duration_minutes = 525601\n"),
				ExpectError: regexp.MustCompile("between 1 and 525600"),
			},
		},
	})
}

// disabled, device_code_enabled and token_signing_alg (Pocket ID 3) reach the
// server, import back, and are kept when the configuration leaves them out.
func TestAccResourceClient_v3Settings(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc-v3settings")
	empty := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}
	check := func(disabled, deviceCode bool, alg string) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			var got struct {
				Disabled   bool   `json:"disabled"`
				DeviceCode bool   `json:"deviceCodeEnabled"`
				Alg        string `json:"tokenSigningAlg"`
			}
			id := s.RootModule().Resources["pocketid_client.test"].Primary.ID
			if status, err := testAccAPI("GET", "/api/admin/clients/"+id, nil, &got); err != nil || status != http.StatusOK {
				return fmt.Errorf("client read failed: HTTP %d %v", status, err)
			}
			if got.Disabled != disabled || got.DeviceCode != deviceCode || got.Alg != alg {
				return fmt.Errorf("server settings are %+v", got)
			}
			return nil
		}
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccSettingsConfig(name, "  disabled = true\n  device_code_enabled = false\n  token_signing_alg = \"ES256\"\n"),
				Check:  check(true, false, "ES256"),
			},
			{ResourceName: "pocketid_client.test", ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"client_secret"}},
			{Config: testAccSettingsConfig(name+"-renamed", ""), Check: check(true, false, "ES256")},
			{Config: testAccSettingsConfig(name+"-renamed", ""), ConfigPlanChecks: empty},
			{
				Config: testAccSettingsConfig(name, "  disabled = false\n  device_code_enabled = true\n  token_signing_alg = \"\"\n"),
				Check:  check(false, true, ""),
			},
			{
				Config:      testAccSettingsConfig(name, "  description = \"no longer exists\"\n"),
				ExpectError: regexp.MustCompile("at most 0"),
			},
			// The destroy after the test uses the last configuration.
			{Config: testAccSettingsConfig(name, "")},
		},
	})
}
