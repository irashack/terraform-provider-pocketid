//go:build acc
// +build acc

package provider_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// A locale the configuration does not declare is the server's: Pocket ID 3
// can set one on a user that had none ("en" after an upgrade), and the provider must
// not plan to clear it. Removing a declared locale keeps it too.
func TestAccResourceUser_undeclaredLocaleKept(t *testing.T) {
	resourceName := "pocketid_user.test"
	var userID string

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccResourceUserConfig_basic("locale-kept", "locale-kept@example.com"),
				Check: resource.ComposeAggregateTestCheckFunc(
					func(s *terraform.State) error {
						userID = s.RootModule().Resources[resourceName].Primary.ID
						return nil
					},
				),
			},
			{
				// The server sets a locale behind the provider's back.
				PreConfig: func() {
					var user map[string]any
					if status, err := testAccAPI(http.MethodGet, "/api/admin/users/"+userID, nil, &user); err != nil || status != http.StatusOK {
						t.Fatalf("read user: status %d, %v", status, err)
					}
					user["locale"] = "en"
					if status, err := testAccAPI(http.MethodPut, "/api/admin/users/"+userID, user, nil); err != nil || status != http.StatusOK {
						t.Fatalf("set locale: status %d, %v", status, err)
					}
				},
				Config: testAccResourceUserConfig_basic("locale-kept", "locale-kept@example.com"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr(resourceName, "locale", "en"),
			},
			{
				Config: testAccResourceUserConfig_withLocale("locale-kept", "locale-kept@example.com", "fr"),
				Check:  resource.TestCheckResourceAttr(resourceName, "locale", "fr"),
			},
			{
				Config: testAccResourceUserConfig_basic("locale-kept", "locale-kept@example.com"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "locale", "fr"),
					func(*terraform.State) error {
						var user map[string]any
						if status, err := testAccAPI(http.MethodGet, "/api/admin/users/"+userID, nil, &user); err != nil || status != http.StatusOK {
							return fmt.Errorf("read user: status %d, %v", status, err)
						}
						if user["locale"] != "fr" {
							return fmt.Errorf("server locale is %v, want fr", user["locale"])
						}
						return nil
					},
				),
			},
		},
	})
}
