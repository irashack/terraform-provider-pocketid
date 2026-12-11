package datasources_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/irashack/terraform-provider-pocketid/internal/client"
	"github.com/irashack/terraform-provider-pocketid/internal/datasources"
)

// Test User Data Source
func TestUserDataSource_Metadata(t *testing.T) {
	ctx := context.Background()
	ds := datasources.NewUserDataSource()

	req := datasource.MetadataRequest{
		ProviderTypeName: "pocketid",
	}
	resp := &datasource.MetadataResponse{}

	ds.Metadata(ctx, req, resp)

	assert.Equal(t, "pocketid_user", resp.TypeName)
}

func TestUserDataSource_Schema(t *testing.T) {
	ctx := context.Background()
	ds := datasources.NewUserDataSource()

	req := datasource.SchemaRequest{}
	resp := &datasource.SchemaResponse{}

	ds.Schema(ctx, req, resp)

	assert.False(t, resp.Diagnostics.HasError())
	assert.NotNil(t, resp.Schema)
	assert.NotEmpty(t, resp.Schema.Description)

	// Verify attributes exist
	expectedAttributes := []string{
		"id", "username", "email", "first_name", "last_name",
		"display_name", "email_verified",
		"is_admin", "locale", "disabled", "groups",
	}

	for _, attr := range expectedAttributes {
		_, ok := resp.Schema.Attributes[attr]
		assert.True(t, ok, "Schema should have %s attribute", attr)
	}

	// Check specific attribute types
	idAttr, ok := resp.Schema.Attributes["id"].(schema.StringAttribute)
	assert.True(t, ok)
	assert.True(t, idAttr.Optional)
	assert.True(t, idAttr.Computed)

	usernameAttr, ok := resp.Schema.Attributes["username"].(schema.StringAttribute)
	assert.True(t, ok)
	assert.True(t, usernameAttr.Optional)
	assert.True(t, usernameAttr.Computed)

	displayNameAttr, ok := resp.Schema.Attributes["display_name"].(schema.StringAttribute)
	assert.True(t, ok)
	assert.True(t, displayNameAttr.Computed)

	emailVerifiedAttr, ok := resp.Schema.Attributes["email_verified"].(schema.BoolAttribute)
	assert.True(t, ok)
	assert.True(t, emailVerifiedAttr.Computed)

	groupsAttr, ok := resp.Schema.Attributes["groups"].(schema.SetAttribute)
	assert.True(t, ok, "groups should be a SetAttribute")
	assert.True(t, groupsAttr.Computed)
}

func TestUserDataSource_Configure(t *testing.T) {
	ctx := context.Background()

	testCases := []struct {
		name          string
		providerData  interface{}
		expectError   bool
		errorContains string
	}{
		{
			name:         "valid_client",
			providerData: &client.Client{},
			expectError:  false,
		},
		{
			name:         "nil_provider_data",
			providerData: nil,
			expectError:  false,
		},
		{
			name:          "invalid_provider_data_type",
			providerData:  []string{"invalid"},
			expectError:   true,
			errorContains: "Expected *client.Client",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ds := datasources.NewUserDataSource()

			configurable, ok := ds.(datasource.DataSourceWithConfigure)
			require.True(t, ok)

			req := datasource.ConfigureRequest{
				ProviderData: tc.providerData,
			}
			resp := &datasource.ConfigureResponse{}

			configurable.Configure(ctx, req, resp)

			if tc.expectError {
				assert.True(t, resp.Diagnostics.HasError())
				assert.Contains(t, resp.Diagnostics.Errors()[0].Detail(), tc.errorContains)
			} else {
				assert.False(t, resp.Diagnostics.HasError())
			}
		})
	}
}

// TestUserDataSource_Schema_EmailLookup verifies that email, like username, is
// an Optional+Computed lookup key rather than a read-only attribute.
func TestUserDataSource_Schema_EmailLookup(t *testing.T) {
	ctx := context.Background()
	ds := datasources.NewUserDataSource()

	resp := &datasource.SchemaResponse{}
	ds.Schema(ctx, datasource.SchemaRequest{}, resp)
	require.False(t, resp.Diagnostics.HasError())

	emailAttr, ok := resp.Schema.Attributes["email"].(schema.StringAttribute)
	require.True(t, ok, "email should be a StringAttribute")
	assert.True(t, emailAttr.Optional, "email should be usable as a lookup key")
	assert.True(t, emailAttr.Computed, "email should also be populated on lookup by id/username")
}

func configureUserDataSource(t *testing.T, c *client.Client) datasource.DataSource {
	t.Helper()
	ds := datasources.NewUserDataSource()
	configurable := ds.(datasource.DataSourceWithConfigure)
	resp := &datasource.ConfigureResponse{}
	configurable.Configure(context.Background(), datasource.ConfigureRequest{ProviderData: c}, resp)
	require.False(t, resp.Diagnostics.HasError())
	return ds
}

func userDataSourceSchema(t *testing.T, ds datasource.DataSource) schema.Schema {
	t.Helper()
	resp := &datasource.SchemaResponse{}
	ds.Schema(context.Background(), datasource.SchemaRequest{}, resp)
	require.False(t, resp.Diagnostics.HasError())
	return resp.Schema
}

// usersListServer serves GET /api/admin/users with a fixed list, for exercising the
// username/email lookup paths that list-and-filter client-side.
func usersListServer(t *testing.T, users []client.User) *client.Client {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, ok := strings.CutPrefix(r.URL.Path, "/api/admin/users/"); ok && r.Method == http.MethodGet {
			// Pocket ID 3 lists users without their groups, so each listed
			// user is then read in full.
			for _, user := range users {
				if user.ID == id {
					w.Header().Set("Content-Type", "application/json")
					require.NoError(t, json.NewEncoder(w).Encode(user))
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/admin/users" {
			w.Header().Set("Content-Type", "application/json")
			// Well-formed pagination metadata for a single-page result:
			// ListAllUsers treats a nonempty page with no valid totalPages
			// as malformed and errors rather than guessing.
			totalPages := 1
			if len(users) == 0 {
				totalPages = 0
			}
			_ = json.NewEncoder(w).Encode(client.PaginatedResponse[client.User]{
				Data: users,
				Pagination: client.PaginationInfo{
					TotalItems:   len(users),
					CurrentPage:  1,
					ItemsPerPage: len(users),
					TotalPages:   totalPages,
				},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)

	c, err := client.NewClient(server.URL, "test-token", false, 30)
	require.NoError(t, err)
	return c
}

func userDataSourceConfig(ctx context.Context, t *testing.T, sch schema.Schema, id, username, email string) tfsdk.Config {
	t.Helper()
	return tfsdk.Config{
		Schema: sch,
		Raw: tftypes.NewValue(sch.Type().TerraformType(ctx), map[string]tftypes.Value{
			"id":             stringOrNull(id),
			"username":       stringOrNull(username),
			"email":          stringOrNull(email),
			"first_name":     tftypes.NewValue(tftypes.String, nil),
			"last_name":      tftypes.NewValue(tftypes.String, nil),
			"display_name":   tftypes.NewValue(tftypes.String, nil),
			"email_verified": tftypes.NewValue(tftypes.Bool, nil),
			"is_admin":       tftypes.NewValue(tftypes.Bool, nil),
			"locale":         tftypes.NewValue(tftypes.String, nil),
			"disabled":       tftypes.NewValue(tftypes.Bool, nil),
			"ldap_id":        tftypes.NewValue(tftypes.String, nil),
			"groups":         tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, nil),
			"custom_claims":  tftypes.NewValue(tftypes.Map{ElementType: tftypes.String}, nil),
		}),
	}
}

func stringOrNull(v string) tftypes.Value {
	if v == "" {
		return tftypes.NewValue(tftypes.String, nil)
	}
	return tftypes.NewValue(tftypes.String, v)
}

func TestUserDataSource_Read_ByEmail(t *testing.T) {
	ctx := context.Background()
	c := usersListServer(t, []client.User{
		{ID: "00000000-0000-4000-8000-000000000001", Username: "alice", Email: "alice@example.com", DisplayName: "Alice"},
		{ID: "00000000-0000-4000-8000-000000000002", Username: "bob", Email: "bob@example.com", DisplayName: "Bob"},
	})
	ds := configureUserDataSource(t, c)
	sch := userDataSourceSchema(t, ds)

	readResp := &datasource.ReadResponse{
		State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(sch.Type().TerraformType(ctx), nil)},
	}
	ds.Read(ctx, datasource.ReadRequest{Config: userDataSourceConfig(ctx, t, sch, "", "", "bob@example.com")}, readResp)
	require.False(t, readResp.Diagnostics.HasError(), "%v", readResp.Diagnostics)

	var id, username string
	require.False(t, readResp.State.GetAttribute(ctx, path.Root("id"), &id).HasError())
	require.False(t, readResp.State.GetAttribute(ctx, path.Root("username"), &username).HasError())
	assert.Equal(t, "00000000-0000-4000-8000-000000000002", id)
	assert.Equal(t, "bob", username)
}

// TestUserDataSource_Read_ByEmail_UserOnPageTwo is the P2 regression test:
// ListUsers() alone only sees the first page (server default 20 items), so
// a user beyond it was silently unfindable. This uses a fake server that
// genuinely paginates (unlike usersListServer above) to prove the lookup
// now follows every page via ListAllUsers.
func TestUserDataSource_Read_ByEmail_UserOnPageTwo(t *testing.T) {
	ctx := context.Background()
	users := make([]client.User, 150)
	for i := range users {
		users[i] = client.User{
			ID:       fmt.Sprintf("00000000-0000-4000-8000-%012d", i),
			Username: fmt.Sprintf("user%d", i),
			Email:    fmt.Sprintf("user%d@example.com", i),
		}
	}
	// user149 is index 149, past both the server's default page size (20)
	// and ListAllUsers' own request size (100): it can only be found by
	// following pagination through at least a second page.
	c := paginatedUsersDataSourceServer(t, users)
	ds := configureUserDataSource(t, c)
	sch := userDataSourceSchema(t, ds)

	readResp := &datasource.ReadResponse{
		State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(sch.Type().TerraformType(ctx), nil)},
	}
	ds.Read(ctx, datasource.ReadRequest{Config: userDataSourceConfig(ctx, t, sch, "", "", "user149@example.com")}, readResp)
	require.False(t, readResp.Diagnostics.HasError(), "%v", readResp.Diagnostics)

	var id, username string
	require.False(t, readResp.State.GetAttribute(ctx, path.Root("id"), &id).HasError())
	require.False(t, readResp.State.GetAttribute(ctx, path.Root("username"), &username).HasError())
	assert.Equal(t, "00000000-0000-4000-8000-000000000149", id)
	assert.Equal(t, "user149", username)
}

func TestUserDataSource_Read_ByEmail_NotFound(t *testing.T) {
	ctx := context.Background()
	c := usersListServer(t, []client.User{
		{ID: "00000000-0000-4000-8000-000000000001", Username: "alice", Email: "alice@example.com"},
	})
	ds := configureUserDataSource(t, c)
	sch := userDataSourceSchema(t, ds)

	readResp := &datasource.ReadResponse{
		State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(sch.Type().TerraformType(ctx), nil)},
	}
	ds.Read(ctx, datasource.ReadRequest{Config: userDataSourceConfig(ctx, t, sch, "", "", "missing@example.com")}, readResp)
	assert.True(t, readResp.Diagnostics.HasError())
}

func TestUserDataSource_Read_NoLookupKey(t *testing.T) {
	ctx := context.Background()
	c := usersListServer(t, nil)
	ds := configureUserDataSource(t, c)
	sch := userDataSourceSchema(t, ds)

	readResp := &datasource.ReadResponse{
		State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(sch.Type().TerraformType(ctx), nil)},
	}
	ds.Read(ctx, datasource.ReadRequest{Config: userDataSourceConfig(ctx, t, sch, "", "", "")}, readResp)
	require.True(t, readResp.Diagnostics.HasError())
	assert.Contains(t, readResp.Diagnostics.Errors()[0].Summary(), "Missing Required Argument")
}

func TestUserDataSource_Read_ConflictingLookupKeys(t *testing.T) {
	ctx := context.Background()
	c := usersListServer(t, nil)
	ds := configureUserDataSource(t, c)
	sch := userDataSourceSchema(t, ds)

	readResp := &datasource.ReadResponse{
		State: tfsdk.State{Schema: sch, Raw: tftypes.NewValue(sch.Type().TerraformType(ctx), nil)},
	}
	ds.Read(ctx, datasource.ReadRequest{Config: userDataSourceConfig(ctx, t, sch, "", "alice", "alice@example.com")}, readResp)
	require.True(t, readResp.Diagnostics.HasError())
	assert.Contains(t, readResp.Diagnostics.Errors()[0].Summary(), "Conflicting Arguments")
}

// TestUserDataSource_ConfigValidators is the P3 fix: id/username/email
// exactly-one-of enforcement should happen at plan/validate time via
// ConfigValidators, not only inside Read.
func TestUserDataSource_ConfigValidators(t *testing.T) {
	ctx := context.Background()
	ds := datasources.NewUserDataSource()
	withValidators, ok := ds.(datasource.DataSourceWithConfigValidators)
	require.True(t, ok, "pocketid_user data source should implement DataSourceWithConfigValidators")

	sch := userDataSourceSchema(t, ds)
	validators := withValidators.ConfigValidators(ctx)
	require.NotEmpty(t, validators)

	testCases := []struct {
		name                string
		id, username, email string
		expectError         bool
	}{
		{name: "none", expectError: true},
		{name: "id_only", id: "00000000-0000-4000-8000-000000000001", expectError: false},
		{name: "username_only", username: "alice", expectError: false},
		{name: "email_only", email: "alice@example.com", expectError: false},
		{name: "id_and_username", id: "00000000-0000-4000-8000-000000000001", username: "alice", expectError: true},
		{name: "id_and_email", id: "00000000-0000-4000-8000-000000000001", email: "alice@example.com", expectError: true},
		{name: "all_three", id: "00000000-0000-4000-8000-000000000001", username: "alice", email: "alice@example.com", expectError: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := userDataSourceConfig(ctx, t, sch, tc.id, tc.username, tc.email)
			req := datasource.ValidateConfigRequest{Config: cfg}
			resp := &datasource.ValidateConfigResponse{}
			for _, v := range validators {
				v.ValidateDataSource(ctx, req, resp)
			}
			assert.Equal(t, tc.expectError, resp.Diagnostics.HasError(), "%v", resp.Diagnostics)
		})
	}
}
