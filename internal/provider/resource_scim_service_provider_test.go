//go:build acc
// +build acc

package provider_test

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
	"github.com/stretchr/testify/require"
)

func TestAccResourceScimServiceProvider_basic(t *testing.T) {
	resourceName := "pocketid_scim_service_provider.test"
	rName := acctest.RandomWithPrefix("tf-acc-test")
	clientName := rName + "-client"
	endpoint := "https://scim.example.com/v2"
	token := "test-bearer-token"

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Create and Read testing, including round-trip of the token.
			{
				Config: testAccResourceScimServiceProviderConfig_basic(clientName, endpoint, token),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "endpoint", endpoint),
					testAccCheckSensitiveEquals(resourceName, "token", token),
					resource.TestCheckResourceAttrSet(resourceName, "id"),
					resource.TestCheckResourceAttrSet(resourceName, "client_id"),
					resource.TestCheckResourceAttrSet(resourceName, "created_at"),
					testAccCheckScimServiceProviderExists(resourceName),
				),
			},
			// ImportState testing using the OIDC client ID.
			{
				ResourceName:      resourceName,
				ImportState:       true,
				ImportStateVerify: true,
				// Import is keyed on the OIDC client ID, not the SCIM config ID,
				// so the import ID must be the client_id attribute value.
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					rs, ok := s.RootModule().Resources[resourceName]
					if !ok {
						return "", fmt.Errorf("Not found: %s", resourceName)
					}
					return rs.Primary.Attributes["client_id"], nil
				},
				// Pocket ID 3 never returns the token, so the imported state
				// has none; the next apply sends the configured one again.
				// pocket-id returns created_at with nanosecond precision on
				// create but truncated to seconds on GET, so it cannot be
				// verified byte-for-byte after import.
				ImportStateVerifyIgnore: []string{"created_at", "token"},
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("expected one imported state, got %d", len(states))
					}
					if value, ok := states[0].Attributes["token"]; ok && value != "" {
						return fmt.Errorf("the imported state holds a token")
					}
					return nil
				},
			},
			// Update and Read testing.
			{
				Config: testAccResourceScimServiceProviderConfig_basic(clientName, endpoint+"/updated", token),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "endpoint", endpoint+"/updated"),
					testAccCheckSensitiveEquals(resourceName, "token", token),
				),
			},
		},
	})
}

func testAccCheckScimServiceProviderExists(resourceName string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[resourceName]
		if !ok {
			return fmt.Errorf("Not found: %s", resourceName)
		}

		if rs.Primary.ID == "" {
			return fmt.Errorf("No SCIM service provider ID is set")
		}

		return nil
	}
}

func testAccResourceScimServiceProviderConfig_basic(clientName, endpoint, token string) string {
	return testAccProviderConfig() + fmt.Sprintf(`
resource "pocketid_client" "test" {
  name          = %[1]q
  callback_urls = ["https://example.com/callback"]
}

resource "pocketid_scim_service_provider" "test" {
  client_id = pocketid_client.test.id
  endpoint  = %[2]q
  token     = %[3]q
}
`, clientName, endpoint, token)
}

// scimServerView is what the fixture's Pocket ID holds for a client's SCIM
// service provider. Pocket ID 3 never returns the token, only whether it
// holds one.
type scimServerView struct {
	ID       string `json:"id"`
	Endpoint string `json:"endpoint"`
	HasToken bool   `json:"hasToken"`
}

func testAccScimServerView(clientID string) (scimServerView, error) {
	var view scimServerView
	status, err := testAccAPI("GET", "/api/admin/clients/"+clientID+"/scim-service-provider", nil, &view)
	if err != nil {
		return view, err
	}
	if status != http.StatusOK {
		return view, fmt.Errorf("reading the SCIM service provider answered HTTP %d", status)
	}
	return view, nil
}

// testAccScimPutOutside replaces the SCIM service provider the way an
// administrator would outside Terraform.
func testAccScimPutOutside(t *testing.T, clientID, endpoint, token string) {
	t.Helper()
	view, err := testAccScimServerView(clientID)
	require.NoError(t, err)
	status, err := testAccAPI("PUT", "/api/admin/scim/service-provider/"+view.ID,
		map[string]string{"endpoint": endpoint, "token": token, "clientId": clientID}, nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status)
}

// testAccScimCheckServerToken checks that the server holds a token exactly
// when want is not empty: Pocket ID 3 never returns the token itself.
func testAccScimCheckServerToken(resourceName, want string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[resourceName]
		if !ok {
			return fmt.Errorf("Not found: %s", resourceName)
		}
		view, err := testAccScimServerView(rs.Primary.Attributes["client_id"])
		if err != nil {
			return err
		}
		if view.HasToken != (want != "") {
			return fmt.Errorf("the server holds a token: %t, want %t", view.HasToken, want != "")
		}
		return nil
	}
}

func testAccResourceScimServiceProviderConfig_tokenLine(clientName, endpoint, tokenLine string) string {
	return testAccProviderConfig() + fmt.Sprintf(`
resource "pocketid_client" "test" {
  name          = %[1]q
  callback_urls = ["https://example.com/callback"]
}

resource "pocketid_scim_service_provider" "test" {
  client_id = pocketid_client.test.id
  endpoint  = %[2]q
  %[3]s
}
`, clientName, endpoint, tokenLine)
}

// A token an administrator clears outside Terraform is drift: the next plan
// shows it and an apply restores the configured token.
func TestAccResourceScimServiceProvider_tokenClearedOutsideTerraform(t *testing.T) {
	resourceName := "pocketid_scim_service_provider.test"
	clientName := acctest.RandomWithPrefix("tf-acc-scim-drift")
	endpoint := "https://scim.example.com/v2"
	config := testAccResourceScimServiceProviderConfig_basic(clientName, endpoint, "configured-token")
	var clientID string

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCheckSensitiveEquals(resourceName, "token", "configured-token"),
					testAccScimCheckServerToken(resourceName, "configured-token"),
					func(s *terraform.State) error {
						clientID = s.RootModule().Resources[resourceName].Primary.Attributes["client_id"]
						return nil
					},
				),
			},
			{
				// The refresh must see the empty token and the plan must repair it.
				PreConfig:          func() { testAccScimPutOutside(t, clientID, endpoint, "") },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCheckSensitiveEquals(resourceName, "token", "configured-token"),
					testAccScimCheckServerToken(resourceName, "configured-token"),
				),
			},
			{
				// Pocket ID 3 never returns the token, so one changed outside
				// Terraform is not detected (documented).
				PreConfig: func() { testAccScimPutOutside(t, clientID, endpoint, "changed-outside") },
				Config:    config,
				PlanOnly:  true,
			},
		},
	})
}

// A configuration without a token, and one with an explicitly empty token,
// both mean "no token" and plan empty after every refresh. (Each step also
// asserts the empty plan the test framework runs after its apply.)
func TestAccResourceScimServiceProvider_noTokenDoesNotChurn(t *testing.T) {
	resourceName := "pocketid_scim_service_provider.test"
	clientName := acctest.RandomWithPrefix("tf-acc-scim-notoken")
	endpoint := "https://scim.example.com/v2"

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccResourceScimServiceProviderConfig_tokenLine(clientName, endpoint, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(resourceName, "token"),
					testAccScimCheckServerToken(resourceName, ""),
				),
			},
			{
				Config:   testAccResourceScimServiceProviderConfig_tokenLine(clientName, endpoint, ""),
				PlanOnly: true,
			},
			{
				// Setting the token to "" is a change from null that the server
				// cannot tell apart; it must apply cleanly and then stay quiet.
				Config: testAccResourceScimServiceProviderConfig_tokenLine(clientName, endpoint, `token = ""`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCheckSensitiveEquals(resourceName, "token", ""),
					testAccScimCheckServerToken(resourceName, ""),
				),
			},
			{
				Config:   testAccResourceScimServiceProviderConfig_tokenLine(clientName, endpoint, `token = ""`),
				PlanOnly: true,
			},
		},
	})
}

// A SCIM service provider deleted outside Terraform plans a new one; before,
// the refresh failed and wedged every plan.
func TestAccResourceScimServiceProvider_deletedOutsideTerraform(t *testing.T) {
	resourceName := "pocketid_scim_service_provider.test"
	clientName := acctest.RandomWithPrefix("tf-acc-scim-gone")
	config := testAccResourceScimServiceProviderConfig_basic(clientName, "https://scim.example.com/v2", "configured-token")
	var firstID string

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: func(s *terraform.State) error {
					firstID = s.RootModule().Resources[resourceName].Primary.ID
					return nil
				},
			},
			{
				PreConfig: func() {
					status, err := testAccAPI("DELETE", "/api/admin/scim/service-provider/"+firstID, nil, nil)
					require.NoError(t, err)
					require.Equal(t, http.StatusNoContent, status)
				},
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config,
				Check: func(s *terraform.State) error {
					if s.RootModule().Resources[resourceName].Primary.ID == firstID {
						return fmt.Errorf("the SCIM service provider was not created again")
					}
					return nil
				},
			},
		},
	})
}

// testAccScimStateHoldsNo fails when any attribute of the resource in state
// contains secret: the write-only token must never be stored.
func testAccScimStateHoldsNo(resourceName, secret string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[resourceName]
		if !ok {
			return fmt.Errorf("Not found: %s", resourceName)
		}
		for name, value := range rs.Primary.Attributes {
			if strings.Contains(value, secret) {
				return fmt.Errorf("attribute %s holds the write-only token", name)
			}
		}
		return nil
	}
}

func testAccResourceScimServiceProviderConfig_writeOnly(clientName, endpoint, token, version string) string {
	return testAccResourceScimServiceProviderConfig_tokenLine(clientName, endpoint,
		fmt.Sprintf("token_wo = %q\n  token_wo_version = %q", token, version))
}

// The write-only token reaches the server, never the state, and survives an
// update that does not send it again: Pocket ID's PUT clears a token it is
// not sent, so the provider must send back the one it holds. Needs Terraform
// or OpenTofu 1.11 or later.
func TestAccResourceScimServiceProvider_writeOnlyToken(t *testing.T) {
	resourceName := "pocketid_scim_service_provider.test"
	clientName := acctest.RandomWithPrefix("tf-acc-scim-wo")
	endpoint := "https://scim.example.com/v2"
	var clientID string

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
		Steps: []resource.TestStep{
			{
				Config: testAccResourceScimServiceProviderConfig_writeOnly(clientName, endpoint, "wo-token-1", "1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(resourceName, "token"),
					resource.TestCheckNoResourceAttr(resourceName, "token_wo"),
					resource.TestCheckResourceAttr(resourceName, "token_wo_version", "1"),
					testAccScimCheckServerToken(resourceName, "wo-token-1"),
					testAccScimStateHoldsNo(resourceName, "wo-token-1"),
					func(s *terraform.State) error {
						clientID = s.RootModule().Resources[resourceName].Primary.Attributes["client_id"]
						return nil
					},
				),
			},
			{
				// An unrelated update, same version: the server keeps its token.
				Config: testAccResourceScimServiceProviderConfig_writeOnly(clientName, endpoint+"/updated", "wo-token-1", "1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "endpoint", endpoint+"/updated"),
					testAccScimCheckServerToken(resourceName, "wo-token-1"),
					testAccScimStateHoldsNo(resourceName, "wo-token-1"),
				),
			},
			{
				// A different value under the same version is not sent.
				Config: testAccResourceScimServiceProviderConfig_writeOnly(clientName, endpoint+"/again", "not-sent", "1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "endpoint", endpoint+"/again"),
					testAccScimCheckServerToken(resourceName, "wo-token-1"),
				),
			},
			{
				// A new version sends the value again.
				Config: testAccResourceScimServiceProviderConfig_writeOnly(clientName, endpoint+"/again", "wo-token-2", "2"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "token_wo_version", "2"),
					testAccScimCheckServerToken(resourceName, "wo-token-2"),
					testAccScimStateHoldsNo(resourceName, "wo-token-2"),
				),
			},
			{
				// The state holds no token, so a change outside Terraform is
				// not detected; the plan stays empty (documented).
				PreConfig:          func() { testAccScimPutOutside(t, clientID, endpoint+"/again", "changed-outside") },
				Config:             testAccResourceScimServiceProviderConfig_writeOnly(clientName, endpoint+"/again", "wo-token-2", "2"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
			{
				// Bumping the version repairs it.
				Config: testAccResourceScimServiceProviderConfig_writeOnly(clientName, endpoint+"/again", "wo-token-2", "3"),
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccScimCheckServerToken(resourceName, "wo-token-2"),
					testAccScimStateHoldsNo(resourceName, "wo-token-2"),
				),
			},
			{
				// Moving to the plain attribute stores the token again.
				Config: testAccResourceScimServiceProviderConfig_tokenLine(clientName, endpoint+"/again", `token = "plain-token"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCheckSensitiveEquals(resourceName, "token", "plain-token"),
					resource.TestCheckNoResourceAttr(resourceName, "token_wo_version"),
					testAccScimCheckServerToken(resourceName, "plain-token"),
				),
			},
			{
				// And back: the plain token leaves the state, the server keeps it.
				Config: testAccResourceScimServiceProviderConfig_writeOnly(clientName, endpoint+"/again", "plain-token", "4"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(resourceName, "token"),
					testAccScimCheckServerToken(resourceName, "plain-token"),
					testAccScimStateHoldsNo(resourceName, "plain-token"),
				),
			},
		},
	})
}

func TestAccResourceScimServiceProvider_writeOnlyConfigurationRules(t *testing.T) {
	clientName := acctest.RandomWithPrefix("tf-acc-scim-wo-rules")
	endpoint := "https://scim.example.com/v2"

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
		Steps: []resource.TestStep{
			{
				Config: testAccResourceScimServiceProviderConfig_tokenLine(clientName, endpoint,
					"token = \"a\"\n  token_wo = \"b\"\n  token_wo_version = \"1\""),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)token.*token_wo|token_wo.*token`),
			},
			{
				Config:      testAccResourceScimServiceProviderConfig_tokenLine(clientName, endpoint, `token_wo = "b"`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`token_wo_version`),
			},
		},
	})
}

// Import for a write-only configuration seeds the version, so the refresh
// after the import leaves the token out of the state. ImportStateVerify
// compares the imported state with the one the apply produced, which has no
// token either.
func TestAccResourceScimServiceProvider_writeOnlyImport(t *testing.T) {
	resourceName := "pocketid_scim_service_provider.test"
	clientName := acctest.RandomWithPrefix("tf-acc-scim-wo-import")
	endpoint := "https://scim.example.com/v2"
	config := testAccResourceScimServiceProviderConfig_writeOnly(clientName, endpoint, "wo-import-token", "7")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  testAccScimCheckServerToken(resourceName, "wo-import-token"),
			},
			{
				ResourceName: resourceName,
				ImportState:  true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					rs, ok := s.RootModule().Resources[resourceName]
					if !ok {
						return "", fmt.Errorf("Not found: %s", resourceName)
					}
					return rs.Primary.Attributes["client_id"] + ",token_wo_version=7", nil
				},
				ImportStateVerify: true,
				// The token is checked below, never by ImportStateVerify, whose
				// difference output would print it.
				ImportStateVerifyIgnore: []string{"created_at", "token"},
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("expected one imported state, got %d", len(states))
					}
					for name, value := range states[0].Attributes {
						if strings.Contains(value, "wo-import-token") {
							return fmt.Errorf("attribute %s holds the write-only token", name)
						}
					}
					if _, ok := states[0].Attributes["token"]; ok {
						return fmt.Errorf("the imported state holds a token attribute")
					}
					return nil
				},
			},
			{
				// This plans against the state the apply made, not the imported
				// one (ImportStatePersist is off); the import-block tests below
				// plan against the imported state.
				Config:   config,
				PlanOnly: true,
			},
		},
	})
}

// expectNoPlannedToken fails when the plan of the resource carries a value for
// the token or the write-only token, which a write-only import must not leave
// in the state the plan starts from.
type expectNoPlannedToken struct{ address string }

func (e expectNoPlannedToken) CheckPlan(_ context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	for _, change := range req.Plan.ResourceChanges {
		if change.Address != e.address {
			continue
		}
		for _, side := range []any{change.Change.Before, change.Change.After} {
			values, ok := side.(map[string]any)
			if !ok {
				continue
			}
			for _, name := range []string{"token", "token_wo"} {
				if values[name] != nil {
					resp.Error = fmt.Errorf("the plan of %s holds a value for %s", e.address, name)
					return
				}
			}
		}
		return
	}
	resp.Error = fmt.Errorf("the plan has no change for %s", e.address)
}

// An import block plans against the state the import produced. For a
// write-only configuration the plan must be a no-op with no token anywhere in
// it: the version seeded by the import ID matches the configuration's, so no
// update, and nothing for the state to have stored. (The import step above
// verifies the imported state but plans against the apply's state.)
func TestAccResourceScimServiceProvider_writeOnlyImportBlockPlansNoOp(t *testing.T) {
	resourceName := "pocketid_scim_service_provider.test"
	clientName := acctest.RandomWithPrefix("tf-acc-scim-wo-import-block")
	endpoint := "https://scim.example.com/v2"
	config := testAccResourceScimServiceProviderConfig_writeOnly(clientName, endpoint, "wo-import-token", "7")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_11_0)},
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  testAccScimCheckServerToken(resourceName, "wo-import-token"),
			},
			{
				ResourceName:    resourceName,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					rs, ok := s.RootModule().Resources[resourceName]
					if !ok {
						return "", fmt.Errorf("Not found: %s", resourceName)
					}
					return rs.Primary.Attributes["client_id"] + ",token_wo_version=7", nil
				},
				// The step fails unless the import plan is a no-op.
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(resourceName, plancheck.ResourceActionNoop),
						expectNoPlannedToken{address: resourceName},
					},
				},
			},
		},
	})
}

// The ordinary form: a provider without a token imports to a no-op plan.
// (With a token, Pocket ID 3 never returns it, so the first apply after an
// import sends the configured one again.)
func TestAccResourceScimServiceProvider_plainImportBlockPlansNoOp(t *testing.T) {
	resourceName := "pocketid_scim_service_provider.test"
	clientName := acctest.RandomWithPrefix("tf-acc-scim-import-block")
	config := testAccResourceScimServiceProviderConfig_tokenLine(clientName, "https://scim.example.com/v2", "")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				ResourceName:    resourceName,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					rs, ok := s.RootModule().Resources[resourceName]
					if !ok {
						return "", fmt.Errorf("Not found: %s", resourceName)
					}
					return rs.Primary.Attributes["client_id"], nil
				},
				ImportPlanChecks: resource.ImportPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(resourceName, plancheck.ResourceActionNoop),
					},
				},
			},
		},
	})
}
