//go:build acc
// +build acc

package provider_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func testAccGroupNotesConfig(name, friendlyName, notes string) string {
	line := ""
	if notes != "-" {
		line = fmt.Sprintf("  notes         = %q\n", notes)
	}
	return testAccProviderConfig() + fmt.Sprintf(`
resource "pocketid_group" "test" {
  name          = %q
  friendly_name = %q
%s}

data "pocketid_group" "test" {
  id         = pocketid_group.test.id
  depends_on = [pocketid_group.test]
}
`, name, friendlyName, line)
}

// testAccGroupServerNotes checks the notes Pocket ID holds for the group.
func testAccGroupServerNotes(want string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		var group struct {
			Notes string `json:"notes"`
		}
		id := s.RootModule().Resources["pocketid_group.test"].Primary.ID
		status, err := testAccAPI("GET", "/api/admin/user-groups/"+id, nil, &group)
		if err != nil || status != http.StatusOK {
			return fmt.Errorf("reading the group answered HTTP %d: %v", status, err)
		}
		if group.Notes != want {
			return fmt.Errorf("server notes = %q, want %q", group.Notes, want)
		}
		return nil
	}
}

// Group notes (Pocket ID 3): set, kept when omitted (also through a rename,
// which replaces the whole group), changed outside Terraform shown as drift,
// and removed with "".
func TestAccResourceGroup_notes(t *testing.T) {
	resourceName := "pocketid_group.test"
	name := acctest.RandomWithPrefix("tf-acc-notes")
	var groupID string
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccGroupNotesConfig(name, "Notes group", "first notes"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "notes", "first notes"),
					resource.TestCheckResourceAttr("data.pocketid_group.test", "notes", "first notes"),
					testAccGroupServerNotes("first notes"),
					func(s *terraform.State) error {
						groupID = s.RootModule().Resources[resourceName].Primary.ID
						return nil
					},
				),
			},
			{
				// Omitted keeps the server's notes through a rename.
				Config: testAccGroupNotesConfig(name, "Notes group renamed", "-"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "notes", "first notes"),
					testAccGroupServerNotes("first notes"),
				),
			},
			{
				PreConfig: func() {
					status, err := testAccAPI("PUT", "/api/admin/user-groups/"+groupID,
						map[string]string{"name": name, "friendlyName": "Notes group renamed", "notes": "set outside"}, nil)
					if err != nil || status != http.StatusOK {
						t.Fatalf("changing the notes outside Terraform answered HTTP %d: %v", status, err)
					}
				},
				Config:             testAccGroupNotesConfig(name, "Notes group renamed", "first notes"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: testAccGroupNotesConfig(name, "Notes group renamed", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "notes", ""),
					testAccGroupServerNotes(""),
				),
			},
			{
				ResourceName:      resourceName,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}
