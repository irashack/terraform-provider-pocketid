package resources

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/irashack/terraform-provider-pocketid/internal/client"
	"github.com/irashack/terraform-provider-pocketid/internal/valuefree"
)

// Ensure the implementation satisfies the expected interfaces.
var (
	_ resource.Resource                = &groupResource{}
	_ resource.ResourceWithConfigure   = &groupResource{}
	_ resource.ResourceWithImportState = &groupResource{}
)

func init() { register(NewGroupResource) }

// NewGroupResource is a helper function to simplify the provider implementation.
func NewGroupResource() resource.Resource {
	return &groupResource{}
}

// groupResource is the resource implementation.
type groupResource struct {
	client *client.Client
}

// groupResourceModel maps the resource schema data.
type groupResourceModel struct {
	ID           types.String `tfsdk:"id"`
	Name         types.String `tfsdk:"name"`
	FriendlyName types.String `tfsdk:"friendly_name"`
	Notes        types.String `tfsdk:"notes"`
	CustomClaims types.Map    `tfsdk:"custom_claims"`
}

// Metadata returns the resource type name.
func (r *groupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_group"
}

// Schema defines the schema for the resource.
func (r *groupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	defer func() { resp.Schema = valuefree.ResourceSchema(resp.Schema) }()
	resp.Schema = schema.Schema{
		Description:         "Manages a user group in Pocket-ID.",
		MarkdownDescription: "Manages a user group in Pocket-ID. Groups can be used to organize users and control access to OIDC clients.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The ID of the user group.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description:         "The unique name identifier of the user group. This is used as the technical identifier.",
				MarkdownDescription: "The unique name identifier of the user group. This is used as the technical identifier and will be included in tokens.",
				Required:            true,
				Validators:          []validator.String{usersGroupsRuneLength{min: 2, max: 255}},
			},
			"friendly_name": schema.StringAttribute{
				Description: "The friendly display name of the user group, 2 to 50 characters.",
				Required:    true,
				Validators:  []validator.String{usersGroupsRuneLength{min: 2, max: 50}},
			},
			"notes": schema.StringAttribute{
				Description: "Notes about the group, at most 5000 characters (Pocket ID 3). Kept as the server holds them when not set; \"\" removes them.",
				Optional:    true,
				Computed:    true,
				Validators:  []validator.String{usersGroupsRuneLength{min: 0, max: 5000}},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"custom_claims": schema.MapAttribute{
				Description:         "Custom claims to include in the OIDC tokens of users in this group, as a map of claim name to value. Keys and values must not be empty, and reserved claim names (such as 'email', 'groups', 'sub', 'type') are rejected at plan time, as Pocket-ID would reject them.",
				MarkdownDescription: "Custom claims to include in the OIDC tokens of users in this group, as a map of claim name to value. Authoritative: the group has exactly these claims, and none when the attribute is omitted or `{}`. Keys and values must not be empty, and reserved claim names (such as `email`, `groups`, `sub`, `type`) are rejected at plan time, as Pocket-ID would reject them.",
				Optional:            true,
				ElementType:         types.StringType,
				Validators:          customClaimsValidators(),
			},
		},
	}
}

// Configure adds the provider configured client to the resource.
func (r *groupResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *client.Client, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}

	r.client = client
}

// Create creates the resource and sets the initial Terraform state.
func (r *groupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	// Retrieve values from plan
	var plan groupResourceModel
	diags := req.Plan.Get(ctx, &plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Convert the claims before anything is created, so a conversion error
	// cannot leave a new group behind.
	var claims []client.CustomClaim
	if !plan.CustomClaims.IsNull() && !plan.CustomClaims.IsUnknown() {
		converted, claimDiags := customClaimsToAPI(ctx, plan.CustomClaims)
		resp.Diagnostics.Append(claimDiags...)
		if resp.Diagnostics.HasError() {
			return
		}
		claims = converted
	}

	// Create the group
	createReq := &client.UserGroupCreateRequest{
		Name:         plan.Name.ValueString(),
		FriendlyName: plan.FriendlyName.ValueString(),
		Notes:        plan.Notes.ValueString(),
	}

	// Configured text never goes to the log (a value can carry the API key
	// by mistake).
	tflog.Debug(ctx, "Creating user group", map[string]any{
		"custom_claims": len(claims),
	})

	groupResp, err := r.client.CreateUserGroup(ctx, createReq)
	if err != nil && groupResp != nil {
		// The group exists under a usable ID, but its answer could not be
		// used (a value in it carries the API key): it is rolled back.
		plan.ID = types.StringValue(groupResp.ID)
		r.failedCreate(ctx, &plan, createAnswerStep, err, resp)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating user group",
			"Could not create user group, unexpected error: "+err.Error(),
		)
		return
	}

	tflog.Debug(ctx, "Created user group", map[string]any{
		"id": groupResp.ID,
	})

	// Set state values
	plan.ID = types.StringValue(groupResp.ID)
	plan.Notes = types.StringValue(groupResp.Notes)

	// Handle custom claims
	if len(claims) > 0 {
		tflog.Debug(ctx, "Updating user group custom claims", map[string]any{
			"id": groupResp.ID,
		})
		updatedClaims, err := r.client.UpdateGroupCustomClaims(ctx, groupResp.ID, claims)
		if err == nil {
			err = checkCustomClaims(claims, updatedClaims)
		}
		if err != nil {
			r.failedCreate(ctx, &plan, "custom claims", err, resp)
			return
		}
		claimsMap, claimDiags := customClaimsToState(ctx, updatedClaims, plan.CustomClaims)
		if claimDiags.HasError() {
			r.failedCreate(ctx, &plan, "custom claims", errors.New("the server's custom claims could not be stored"), resp)
			return
		}
		plan.CustomClaims = claimsMap
	}

	// Set the state
	diags = resp.State.Set(ctx, &plan)
	resp.Diagnostics.Append(diags...)
}

// Read refreshes the Terraform state with the latest data.
func (r *groupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	// Get current state
	var state groupResourceModel
	diags := req.State.Get(ctx, &state)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !knownIdentitiesOK(r.client, &resp.Diagnostics, "state", knownAs("user group", state.ID)) {
		return
	}

	tflog.Debug(ctx, "Reading user group", map[string]any{
		"id": state.ID.ValueString(),
	})

	// Get group from API
	groupResp, err := r.client.GetUserGroup(ctx, state.ID.ValueString())
	if err != nil {
		// Only Pocket ID's own "User group not found" proves the group is
		// gone; a proxy's or a missing route's 404 stays an error.
		if client.IsNotFound(err, client.ResourceUserGroup) {
			tflog.Warn(ctx, "User group no longer exists, removing it from state", map[string]any{
				"id": state.ID.ValueString(),
			})
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Error reading user group",
			"Could not read user group ID "+state.ID.ValueString()+": "+err.Error(),
		)
		return
	}

	// Update state from API response
	state.Name = types.StringValue(groupResp.Name)
	state.FriendlyName = types.StringValue(groupResp.FriendlyName)
	state.Notes = types.StringValue(groupResp.Notes)

	// Update custom claims
	claimsMap, claimDiags := customClaimsToState(ctx, groupResp.CustomClaims, state.CustomClaims)
	resp.Diagnostics.Append(claimDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	state.CustomClaims = claimsMap

	// Set the state
	diags = resp.State.Set(ctx, &state)
	resp.Diagnostics.Append(diags...)
}

// Update updates the resource and sets the updated Terraform state on success.
func (r *groupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	// Retrieve values from plan
	var plan groupResourceModel
	diags := req.Plan.Get(ctx, &plan)
	resp.Diagnostics.Append(diags...)

	// Retrieve current state
	var state groupResourceModel
	diags = req.State.Get(ctx, &state)
	resp.Diagnostics.Append(diags...)

	if resp.Diagnostics.HasError() {
		return
	}
	if !knownIdentitiesOK(r.client, &resp.Diagnostics, "state", knownAs("user group", state.ID)) {
		return
	}

	// Update the group's names only when they change: Pocket ID refuses any
	// update of a group LDAP manages, while it still accepts its claims.
	if !plan.Name.Equal(state.Name) || !plan.FriendlyName.Equal(state.FriendlyName) || !plan.Notes.Equal(state.Notes) {
		updateReq := &client.UserGroupCreateRequest{
			Name:         plan.Name.ValueString(),
			FriendlyName: plan.FriendlyName.ValueString(),
			Notes:        plan.Notes.ValueString(),
		}

		tflog.Debug(ctx, "Updating user group", map[string]any{
			"id": plan.ID.ValueString(),
		})

		_, err := r.client.UpdateUserGroup(ctx, plan.ID.ValueString(), updateReq)
		if client.HasErrorCode(err, client.CodeLDAPUserGroupUpdate) {
			resp.Diagnostics.AddError("User group is managed by LDAP",
				"Pocket ID refuses to change the name or friendly name of user group "+plan.ID.ValueString()+
					" because it is synchronized from LDAP and LDAP is enabled. Change it in the directory, or make the configuration match it; nothing was changed.")
			return
		}
		if err != nil {
			resp.Diagnostics.AddError(
				"Error updating user group",
				"Could not update user group, unexpected error: "+err.Error(),
			)
			return
		}
	}

	// Handle custom claims. The API performs a full replace, so any change to the
	// map (including clearing it) is applied by sending the full desired list.
	if !plan.CustomClaims.Equal(state.CustomClaims) {
		claims, claimDiags := customClaimsToAPI(ctx, plan.CustomClaims)
		resp.Diagnostics.Append(claimDiags...)
		if resp.Diagnostics.HasError() {
			return
		}

		tflog.Debug(ctx, "Updating user group custom claims", map[string]any{
			"id": plan.ID.ValueString(),
		})
		updatedClaims, err := r.client.UpdateGroupCustomClaims(ctx, plan.ID.ValueString(), claims)
		if err != nil {
			resp.Diagnostics.AddError(
				"Error updating user group custom claims",
				"Could not update user group custom claims: "+err.Error(),
			)
			return
		}

		claimsMap, claimDiags := customClaimsToState(ctx, updatedClaims, plan.CustomClaims)
		resp.Diagnostics.Append(claimDiags...)
		if resp.Diagnostics.HasError() {
			return
		}
		plan.CustomClaims = claimsMap
		if err := checkCustomClaims(claims, updatedClaims); err != nil {
			// The replacement was made: record what the group holds.
			resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
			resp.Diagnostics.AddError("Error updating user group custom claims", err.Error())
			return
		}
	}

	// Set the state
	diags = resp.State.Set(ctx, &plan)
	resp.Diagnostics.Append(diags...)
}

// Delete deletes the resource and removes the Terraform state on success.
func (r *groupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	// Retrieve values from state
	var state groupResourceModel
	diags := req.State.Get(ctx, &state)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !knownIdentitiesOK(r.client, &resp.Diagnostics, "state", knownAs("user group", state.ID)) {
		return
	}

	tflog.Debug(ctx, "Deleting user group", map[string]any{
		"id": state.ID.ValueString(),
	})

	// Delete the group. A group Pocket ID confirms is already gone needs no
	// deletion; any other error, including a generic 404, stays an error.
	err := r.client.DeleteUserGroup(ctx, state.ID.ValueString())
	if client.HasErrorCode(err, client.CodeLDAPUserGroupUpdate) {
		resp.Diagnostics.AddError("User group is managed by LDAP",
			"Pocket ID refuses to delete user group "+state.ID.ValueString()+" because it is synchronized from LDAP and LDAP is enabled. "+
				"Remove it from the directory, or remove it from Terraform state without destroying it (a removed block or terraform state rm).")
		return
	}
	if err != nil && client.IsNotFound(err, client.ResourceUserGroup) {
		tflog.Warn(ctx, "User group was already deleted", map[string]any{
			"id": state.ID.ValueString(),
		})
		return
	}
	if err != nil {
		resp.Diagnostics.AddError(
			"Error deleting user group",
			"Could not delete user group, unexpected error: "+err.Error(),
		)
		return
	}

	tflog.Debug(ctx, "Deleted user group", map[string]any{
		"id": state.ID.ValueString(),
	})
}

// failedCreate handles a step that failed after Pocket ID created the group
// (plan.ID is set): the new group is deleted, and only a confirmed deletion
// lets Create end without state. Otherwise the group's ID stays in state, so
// Terraform keeps track of it (marked for replacement), and the diagnostic
// says what is known.
func (r *groupResource) failedCreate(ctx context.Context, plan *groupResourceModel, step string, cause error, resp *resource.CreateResponse) {
	outcome := rollBackAccountObject(ctx, createdAccountObject{
		kind: "user group", id: plan.ID.ValueString(), missing: client.ResourceUserGroup,
		remove: r.client.DeleteUserGroup,
		read: func(ctx context.Context, id string) error {
			_, err := r.client.GetUserGroup(ctx, id)
			return err
		},
	}, step, cause)
	if !outcome.gone {
		if plan.Notes.IsUnknown() {
			plan.Notes = types.StringValue("")
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	}
	resp.Diagnostics.AddError(outcome.summary, outcome.detail)
}

// ImportState imports an existing resource into Terraform.
func (r *groupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if err := r.client.ValidateIdentifier("user group", req.ID); err != nil {
		resp.Diagnostics.AddError("Invalid import ID", "Import a pocketid_group by its ID (a UUID). "+err.Error())
		return
	}
	// Retrieve import ID and set it as the resource ID
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
