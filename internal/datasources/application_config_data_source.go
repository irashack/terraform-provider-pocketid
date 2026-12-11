package datasources

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/irashack/terraform-provider-pocketid/internal/client"
	"github.com/irashack/terraform-provider-pocketid/internal/valuefree"
)

const applicationConfigID = "application-configuration"

// Ensure the implementation satisfies the expected interfaces.
var (
	_ datasource.DataSource              = &applicationConfigDataSource{}
	_ datasource.DataSourceWithConfigure = &applicationConfigDataSource{}
)

func init() { register(NewApplicationConfigDataSource) }

// NewApplicationConfigDataSource creates a new application configuration data source.
func NewApplicationConfigDataSource() datasource.DataSource {
	return &applicationConfigDataSource{}
}

// applicationConfigDataSource is the data source implementation.
type applicationConfigDataSource struct {
	client *client.Client
}

// applicationConfigDataSourceModel describes the data source data model.
type applicationConfigDataSourceModel struct {
	ID types.String `tfsdk:"id"`

	AppName                   types.String `tfsdk:"app_name"`
	SessionDuration           types.String `tfsdk:"session_duration"`
	HomePageURL               types.String `tfsdk:"home_page_url"`
	EmailsVerified            types.String `tfsdk:"emails_verified"`
	DisableAnimations         types.String `tfsdk:"disable_animations"`
	AllowOwnAccountEdit       types.String `tfsdk:"allow_own_account_edit"`
	AllowUserSignups          types.String `tfsdk:"allow_user_signups"`
	SignupDefaultUserGroupIDs types.String `tfsdk:"signup_default_user_group_ids"`
	SignupDefaultCustomClaims types.String `tfsdk:"signup_default_custom_claims"`
	AccentColor               types.String `tfsdk:"accent_color"`
	RequireUserEmail          types.String `tfsdk:"require_user_email"`

	WebauthnUserVerification        types.String `tfsdk:"webauthn_user_verification"`
	WebauthnAllowSyncedPasskeys     types.String `tfsdk:"webauthn_allow_synced_passkeys"`
	WebauthnAuthenticatorAttachment types.String `tfsdk:"webauthn_authenticator_attachment"`
	CIMDURLAllowlist                types.String `tfsdk:"cimd_url_allowlist"`

	SmtpHost           types.String `tfsdk:"smtp_host"`
	SmtpPort           types.String `tfsdk:"smtp_port"`
	SmtpFrom           types.String `tfsdk:"smtp_from"`
	SmtpUser           types.String `tfsdk:"smtp_user"`
	SmtpTls            types.String `tfsdk:"smtp_tls"`
	SmtpSkipCertVerify types.String `tfsdk:"smtp_skip_cert_verify"`

	EmailOneTimeAccessAsAdminEnabled           types.String `tfsdk:"email_one_time_access_as_admin_enabled"`
	EmailOneTimeAccessAsUnauthenticatedEnabled types.String `tfsdk:"email_one_time_access_as_unauthenticated_enabled"`
	EmailApiKeyExpirationEnabled               types.String `tfsdk:"email_api_key_expiration_enabled"`

	LdapEnabled                        types.String `tfsdk:"ldap_enabled"`
	LdapUrl                            types.String `tfsdk:"ldap_url"`
	LdapBindDn                         types.String `tfsdk:"ldap_bind_dn"`
	LdapBase                           types.String `tfsdk:"ldap_base"`
	LdapUserSearchFilter               types.String `tfsdk:"ldap_user_search_filter"`
	LdapUserGroupSearchFilter          types.String `tfsdk:"ldap_user_group_search_filter"`
	LdapSkipCertVerify                 types.String `tfsdk:"ldap_skip_cert_verify"`
	LdapAttributeUserUniqueIdentifier  types.String `tfsdk:"ldap_attribute_user_unique_identifier"`
	LdapAttributeUserUsername          types.String `tfsdk:"ldap_attribute_user_username"`
	LdapAttributeUserEmail             types.String `tfsdk:"ldap_attribute_user_email"`
	LdapAttributeUserFirstName         types.String `tfsdk:"ldap_attribute_user_first_name"`
	LdapAttributeUserLastName          types.String `tfsdk:"ldap_attribute_user_last_name"`
	LdapAttributeUserDisplayName       types.String `tfsdk:"ldap_attribute_user_display_name"`
	LdapAttributeUserProfilePicture    types.String `tfsdk:"ldap_attribute_user_profile_picture"`
	LdapAttributeGroupMember           types.String `tfsdk:"ldap_attribute_group_member"`
	LdapAttributeGroupUniqueIdentifier types.String `tfsdk:"ldap_attribute_group_unique_identifier"`
	LdapAttributeGroupName             types.String `tfsdk:"ldap_attribute_group_name"`
	LdapAdminGroupName                 types.String `tfsdk:"ldap_admin_group_name"`
	LdapSoftDeleteUsers                types.String `tfsdk:"ldap_soft_delete_users"`

	AutoCreateOIDCClientSecret types.String `tfsdk:"auto_create_oidc_client_secret"`

	// Booleans before Pocket ID 2.19.0, modes from it; each is null on a
	// server that does not have it.
	EmailLoginNotificationEnabled types.String `tfsdk:"email_login_notification_enabled"`
	EmailLoginNotificationMode    types.String `tfsdk:"email_login_notification_mode"`
	EmailVerificationEnabled      types.String `tfsdk:"email_verification_enabled"`
	EmailVerification             types.String `tfsdk:"email_verification"`

	// Pocket ID 3 settings; null on older servers.
	AutoCreateClientSecret          types.String `tfsdk:"auto_create_client_secret"`
	SmtpEnabled                     types.String `tfsdk:"smtp_enabled"`
	EmailLoginCodes                 types.String `tfsdk:"email_login_codes"`
	EmailLoginCodesForAdmins        types.String `tfsdk:"email_login_codes_for_admins"`
	DeviceLoginEnabled              types.String `tfsdk:"device_login_enabled"`
	WebauthnAttestation             types.String `tfsdk:"webauthn_attestation"`
	LdapAllowProfilePictureOverride types.String `tfsdk:"ldap_allow_profile_picture_override"`
	LdapAttributeUserLanguage       types.String `tfsdk:"ldap_attribute_user_language"`
	EnabledFeatures                 types.String `tfsdk:"enabled_features"`
}

func computedString(description string, sensitive bool) schema.StringAttribute {
	return schema.StringAttribute{
		Description: description,
		Computed:    true,
		Sensitive:   sensitive,
	}
}

// deprecatedComputedString is a computed attribute a newer Pocket ID replaced
// with the attribute named replacement.
func deprecatedComputedString(description, replacement string) schema.StringAttribute {
	attribute := computedString(description, false)
	attribute.DeprecationMessage = "Pocket ID 2.19.0 replaced this setting with " + replacement + ". Use " + replacement + "; this attribute is null on 2.19.0 or later."
	return attribute
}

// Metadata returns the data source type name.
func (d *applicationConfigDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_application_config"
}

// Schema defines the schema for the data source.
func (d *applicationConfigDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	defer func() { resp.Schema = valuefree.DataSourceSchema(resp.Schema) }()
	resp.Schema = schema.Schema{
		Description: "Retrieves the global application configuration of a Pocket-ID instance. The SMTP password and the LDAP bind password are not exposed.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "Fixed identifier of the application configuration singleton.",
				Computed:    true,
			},

			"app_name":                      computedString("The name of the application.", false),
			"session_duration":              computedString("Session duration in minutes.", false),
			"home_page_url":                 computedString("URL of the application home page.", false),
			"emails_verified":               computedString("Whether user emails are considered verified.", false),
			"disable_animations":            computedString("Whether UI animations are disabled. Null on Pocket ID 3.0.0 or later, which removed the setting.", false),
			"allow_own_account_edit":        computedString("Whether users can edit their own account.", false),
			"allow_user_signups":            computedString("User signup mode.", false),
			"signup_default_user_group_ids": computedString("JSON array of the user group IDs every new user is added to.", false),
			"signup_default_custom_claims":  computedString("JSON array of the custom claims every new user gets, as objects with string \"key\" and \"value\" properties.", false),
			"accent_color":                  computedString("Accent color used in the UI. Null on Pocket ID 3.0.0 or later, which removed the setting.", false),
			"require_user_email":            computedString("Whether a user email is required.", false),

			"webauthn_user_verification":        computedString("Passkey user verification: required or preferred.", false),
			"webauthn_allow_synced_passkeys":    computedString("Whether synced passkeys are allowed (true or false).", false),
			"webauthn_authenticator_attachment": computedString("Authenticator attachment: any, platform, or cross-platform.", false),
			"cimd_url_allowlist":                computedString("JSON array of the Client ID Metadata Document URL patterns Pocket ID accepts.", false),

			"smtp_host":             computedString("SMTP server host.", false),
			"smtp_port":             computedString("SMTP server port.", false),
			"smtp_from":             computedString("Email address used as the sender.", false),
			"smtp_user":             computedString("SMTP authentication user.", false),
			"smtp_tls":              computedString("SMTP TLS mode.", false),
			"smtp_skip_cert_verify": computedString("Whether SMTP certificate verification is skipped.", false),

			"email_one_time_access_as_admin_enabled":           computedString("Whether admins can use one-time access email links. Null on Pocket ID 3.0.0 or later, which removed the setting.", false),
			"email_one_time_access_as_unauthenticated_enabled": computedString("Whether unauthenticated users can request one-time access email links. Null on Pocket ID 3.0.0 or later, which removed the setting.", false),
			"email_api_key_expiration_enabled":                 computedString("Whether API key expiration emails are enabled. Null on Pocket ID 3.0.0 or later, which removed the setting.", false),

			"ldap_enabled":                           computedString("Whether LDAP integration is enabled.", false),
			"ldap_url":                               computedString("LDAP server URL.", false),
			"ldap_bind_dn":                           computedString("LDAP bind DN.", false),
			"ldap_base":                              computedString("LDAP search base.", false),
			"ldap_user_search_filter":                computedString("LDAP user search filter.", false),
			"ldap_user_group_search_filter":          computedString("LDAP user group search filter.", false),
			"ldap_skip_cert_verify":                  computedString("Whether LDAP certificate verification is skipped.", false),
			"ldap_attribute_user_unique_identifier":  computedString("LDAP attribute for the user unique identifier.", false),
			"ldap_attribute_user_username":           computedString("LDAP attribute for the username.", false),
			"ldap_attribute_user_email":              computedString("LDAP attribute for the user email.", false),
			"ldap_attribute_user_first_name":         computedString("LDAP attribute for the user first name.", false),
			"ldap_attribute_user_last_name":          computedString("LDAP attribute for the user last name.", false),
			"ldap_attribute_user_display_name":       computedString("LDAP attribute for the user display name.", false),
			"ldap_attribute_user_profile_picture":    computedString("LDAP attribute for the user profile picture.", false),
			"ldap_attribute_group_member":            computedString("LDAP attribute for group membership.", false),
			"ldap_attribute_group_unique_identifier": computedString("LDAP attribute for the group unique identifier.", false),
			"ldap_attribute_group_name":              computedString("LDAP attribute for the group name.", false),
			"ldap_admin_group_name":                  computedString("LDAP group name granting admin privileges.", false),
			"ldap_soft_delete_users":                 computedString("Whether users removed from LDAP are soft-deleted.", false),

			"email_login_notification_enabled":    deprecatedComputedString("Whether login notification emails are enabled. Null on Pocket ID 2.19.0 or later, which replaced the setting with email_login_notification_mode.", "email_login_notification_mode"),
			"email_login_notification_mode":       computedString("When users are e-mailed about a sign-in: \"disabled\", \"always\", \"ipAndUserAgent\" or \"browserRecognition\". Null on a server before Pocket ID 2.19.0, which has email_login_notification_enabled instead, and on Pocket ID 3, where each user chooses.", false),
			"email_verification_enabled":          deprecatedComputedString("Whether email verification is enabled. Null on Pocket ID 2.19.0 or later, which replaced the setting with email_verification.", "email_verification"),
			"email_verification":                  computedString("Whether users verify their e-mail address: \"disabled\", \"optional\" or \"required\". Null on a server before Pocket ID 2.19.0, which has email_verification_enabled instead.", false),
			"auto_create_oidc_client_secret":      computedString("Whether Pocket ID creates a client secret of its own when a confidential OIDC client is created. Null on a server before Pocket ID 2.17.0 and on Pocket ID 3, which renamed it auto_create_client_secret.", false),
			"auto_create_client_secret":           computedString("Whether Pocket ID creates a client secret of its own when a confidential client is created. Null on a server before Pocket ID 3.0.0.", false),
			"smtp_enabled":                        computedString("Whether Pocket ID sends e-mail at all. Null on a server before Pocket ID 3.0.0.", false),
			"email_login_codes":                   computedString("Whether users can ask for a login code by e-mail: \"disabled\", \"enabled\" or \"optIn\". Null on a server before Pocket ID 3.0.0.", false),
			"email_login_codes_for_admins":        computedString("Whether administrators can ask for a login code by e-mail too. Null on a server before Pocket ID 3.0.0.", false),
			"device_login_enabled":                computedString("Whether clients may use the device authorization flow. Null on a server before Pocket ID 3.0.0.", false),
			"webauthn_attestation":                computedString("Which attestation a new passkey must have: \"none\", \"verified\", \"l1\", \"l2\" or \"l3\". Null on a server before Pocket ID 3.0.0.", false),
			"ldap_allow_profile_picture_override": computedString("Whether users synchronized from LDAP may replace their profile picture. Null on a server before Pocket ID 3.0.0.", false),
			"ldap_attribute_user_language":        computedString("LDAP attribute for the user preferred language. Null on a server before Pocket ID 3.0.0.", false),
			"enabled_features":                    computedString("JSON array of the optional features shown in the admin UI. Null on a server before Pocket ID 3.0.0.", false),
		},
	}
}

// Configure adds the provider configured client to the data source.
func (d *applicationConfigDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Data Source Configure Type",
			fmt.Sprintf("Expected *client.Client, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}

	d.client = c
}

// Read refreshes the Terraform state with the latest data.
func (d *applicationConfigDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	tflog.Debug(ctx, "Reading application configuration")

	cfg, err := d.client.GetApplicationConfig(ctx)
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to Read Application Configuration",
			err.Error(),
		)
		return
	}

	data := applicationConfigDataSourceModel{
		ID: types.StringValue(applicationConfigID),

		AppName:                   types.StringValue(cfg.AppName),
		SessionDuration:           types.StringValue(cfg.SessionDuration),
		HomePageURL:               types.StringValue(cfg.HomePageURL),
		EmailsVerified:            types.StringValue(cfg.EmailsVerified),
		DisableAnimations:         types.StringPointerValue(cfg.DisableAnimations),
		AllowOwnAccountEdit:       types.StringValue(cfg.AllowOwnAccountEdit),
		AllowUserSignups:          types.StringValue(cfg.AllowUserSignups),
		SignupDefaultUserGroupIDs: types.StringValue(cfg.SignupDefaultUserGroupIDs),
		SignupDefaultCustomClaims: types.StringValue(cfg.SignupDefaultCustomClaims),
		AccentColor:               types.StringPointerValue(cfg.AccentColor),
		RequireUserEmail:          types.StringValue(cfg.RequireUserEmail),

		WebauthnUserVerification:        types.StringValue(cfg.WebauthnUserVerification),
		WebauthnAllowSyncedPasskeys:     types.StringValue(cfg.WebauthnAllowSyncedPasskeys),
		WebauthnAuthenticatorAttachment: types.StringValue(cfg.WebauthnAuthenticatorAttachment),
		CIMDURLAllowlist:                types.StringValue(cfg.CIMDURLAllowlist),

		SmtpHost:           types.StringValue(cfg.SmtpHost),
		SmtpPort:           types.StringValue(cfg.SmtpPort),
		SmtpFrom:           types.StringValue(cfg.SmtpFrom),
		SmtpUser:           types.StringValue(cfg.SmtpUser),
		SmtpTls:            types.StringValue(cfg.SmtpTls),
		SmtpSkipCertVerify: types.StringValue(cfg.SmtpSkipCertVerify),

		EmailOneTimeAccessAsAdminEnabled:           types.StringPointerValue(cfg.EmailOneTimeAccessAsAdminEnabled),
		EmailOneTimeAccessAsUnauthenticatedEnabled: types.StringPointerValue(cfg.EmailOneTimeAccessAsUnauthenticatedEnabled),
		EmailApiKeyExpirationEnabled:               types.StringPointerValue(cfg.EmailApiKeyExpirationEnabled),

		LdapEnabled:                        types.StringValue(cfg.LdapEnabled),
		LdapUrl:                            types.StringValue(cfg.LdapUrl),
		LdapBindDn:                         types.StringValue(cfg.LdapBindDn),
		LdapBase:                           types.StringValue(cfg.LdapBase),
		LdapUserSearchFilter:               types.StringValue(cfg.LdapUserSearchFilter),
		LdapUserGroupSearchFilter:          types.StringValue(cfg.LdapUserGroupSearchFilter),
		LdapSkipCertVerify:                 types.StringValue(cfg.LdapSkipCertVerify),
		LdapAttributeUserUniqueIdentifier:  types.StringValue(cfg.LdapAttributeUserUniqueIdentifier),
		LdapAttributeUserUsername:          types.StringValue(cfg.LdapAttributeUserUsername),
		LdapAttributeUserEmail:             types.StringValue(cfg.LdapAttributeUserEmail),
		LdapAttributeUserFirstName:         types.StringValue(cfg.LdapAttributeUserFirstName),
		LdapAttributeUserLastName:          types.StringValue(cfg.LdapAttributeUserLastName),
		LdapAttributeUserDisplayName:       types.StringValue(cfg.LdapAttributeUserDisplayName),
		LdapAttributeUserProfilePicture:    types.StringValue(cfg.LdapAttributeUserProfilePicture),
		LdapAttributeGroupMember:           types.StringValue(cfg.LdapAttributeGroupMember),
		LdapAttributeGroupUniqueIdentifier: types.StringValue(cfg.LdapAttributeGroupUniqueIdentifier),
		LdapAttributeGroupName:             types.StringValue(cfg.LdapAttributeGroupName),
		LdapAdminGroupName:                 types.StringValue(cfg.LdapAdminGroupName),
		LdapSoftDeleteUsers:                types.StringValue(cfg.LdapSoftDeleteUsers),

		AutoCreateOIDCClientSecret: types.StringPointerValue(cfg.AutoCreateOIDCClientSecret),

		EmailLoginNotificationEnabled:   types.StringPointerValue(cfg.EmailLoginNotificationEnabled),
		EmailLoginNotificationMode:      types.StringPointerValue(cfg.EmailLoginNotificationMode),
		EmailVerificationEnabled:        types.StringPointerValue(cfg.EmailVerificationEnabled),
		EmailVerification:               types.StringPointerValue(cfg.EmailVerification),
		AutoCreateClientSecret:          types.StringPointerValue(cfg.AutoCreateClientSecret),
		SmtpEnabled:                     types.StringPointerValue(cfg.SmtpEnabled),
		EmailLoginCodes:                 types.StringPointerValue(cfg.EmailLoginCodes),
		EmailLoginCodesForAdmins:        types.StringPointerValue(cfg.EmailLoginCodesForAdmins),
		DeviceLoginEnabled:              types.StringPointerValue(cfg.DeviceLoginEnabled),
		WebauthnAttestation:             types.StringPointerValue(cfg.WebauthnAttestation),
		LdapAllowProfilePictureOverride: types.StringPointerValue(cfg.LdapAllowProfilePictureOverride),
		LdapAttributeUserLanguage:       types.StringPointerValue(cfg.LdapAttributeUserLanguage),
		EnabledFeatures:                 types.StringPointerValue(cfg.EnabledFeatures),
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}
