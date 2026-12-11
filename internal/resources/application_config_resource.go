package resources

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/irashack/terraform-provider-pocketid/internal/client"
	"github.com/irashack/terraform-provider-pocketid/internal/valuefree"
)

// applicationConfigID is the fixed identifier used for the singleton
// application configuration resource.
const applicationConfigID = "application-configuration"

// Ensure the implementation satisfies the expected interfaces.
var (
	_ resource.Resource                = &applicationConfigResource{}
	_ resource.ResourceWithConfigure   = &applicationConfigResource{}
	_ resource.ResourceWithImportState = &applicationConfigResource{}
	_ resource.ResourceWithModifyPlan  = &applicationConfigResource{}
)

func init() { register(NewApplicationConfigResource) }

// NewApplicationConfigResource is a helper function to simplify the provider implementation.
func NewApplicationConfigResource() resource.Resource {
	return &applicationConfigResource{}
}

// applicationConfigResource is the resource implementation.
type applicationConfigResource struct {
	client *client.Client
}

// applicationConfigModel maps the application configuration schema data. It is
// shared in shape with the data source model.
type applicationConfigModel struct {
	ID types.String `tfsdk:"id"`

	// General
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

	// Email / SMTP
	SmtpHost     types.String `tfsdk:"smtp_host"`
	SmtpPort     types.String `tfsdk:"smtp_port"`
	SmtpFrom     types.String `tfsdk:"smtp_from"`
	SmtpUser     types.String `tfsdk:"smtp_user"`
	SmtpPassword types.String `tfsdk:"smtp_password"`
	// Write-only alternative to SmtpPassword; always null in plan and state.
	SmtpPasswordWO        types.String `tfsdk:"smtp_password_wo"`
	SmtpPasswordWOVersion types.String `tfsdk:"smtp_password_wo_version"`
	SmtpTls               types.String `tfsdk:"smtp_tls"`
	SmtpSkipCertVerify    types.String `tfsdk:"smtp_skip_cert_verify"`

	EmailOneTimeAccessAsAdminEnabled           types.String `tfsdk:"email_one_time_access_as_admin_enabled"`
	EmailOneTimeAccessAsUnauthenticatedEnabled types.String `tfsdk:"email_one_time_access_as_unauthenticated_enabled"`
	EmailApiKeyExpirationEnabled               types.String `tfsdk:"email_api_key_expiration_enabled"`

	// LDAP
	LdapEnabled      types.String `tfsdk:"ldap_enabled"`
	LdapUrl          types.String `tfsdk:"ldap_url"`
	LdapBindDn       types.String `tfsdk:"ldap_bind_dn"`
	LdapBindPassword types.String `tfsdk:"ldap_bind_password"`
	// Write-only alternative to LdapBindPassword; always null in plan and state.
	LdapBindPasswordWO                 types.String `tfsdk:"ldap_bind_password_wo"`
	LdapBindPasswordWOVersion          types.String `tfsdk:"ldap_bind_password_wo_version"`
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

	// OIDC (Pocket ID 2.17.0+)
	AutoCreateOIDCClientSecret types.String `tfsdk:"auto_create_oidc_client_secret"`

	// The two e-mail toggles Pocket ID 2.19.0 turned into modes. The boolean
	// attributes are null on 2.19.0 and later, the mode attributes before it.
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

// applicationConfigToModel maps a client.ApplicationConfig onto the framework
// model, preserving the singleton ID.
func applicationConfigToModel(cfg *client.ApplicationConfig, m *applicationConfigModel) {
	m.ID = types.StringValue(applicationConfigID)

	m.AppName = types.StringValue(cfg.AppName)
	m.SessionDuration = types.StringValue(cfg.SessionDuration)
	m.HomePageURL = types.StringValue(cfg.HomePageURL)
	m.EmailsVerified = types.StringValue(cfg.EmailsVerified)
	m.DisableAnimations = types.StringPointerValue(cfg.DisableAnimations)
	m.AllowOwnAccountEdit = types.StringValue(cfg.AllowOwnAccountEdit)
	m.AllowUserSignups = types.StringValue(cfg.AllowUserSignups)
	m.SignupDefaultUserGroupIDs = types.StringValue(cfg.SignupDefaultUserGroupIDs)
	m.SignupDefaultCustomClaims = types.StringValue(cfg.SignupDefaultCustomClaims)
	m.AccentColor = types.StringPointerValue(cfg.AccentColor)
	m.RequireUserEmail = types.StringValue(cfg.RequireUserEmail)

	m.WebauthnUserVerification = types.StringValue(cfg.WebauthnUserVerification)
	m.WebauthnAllowSyncedPasskeys = types.StringValue(cfg.WebauthnAllowSyncedPasskeys)
	m.WebauthnAuthenticatorAttachment = types.StringValue(cfg.WebauthnAuthenticatorAttachment)
	m.CIMDURLAllowlist = types.StringValue(cfg.CIMDURLAllowlist)

	m.SmtpHost = types.StringValue(cfg.SmtpHost)
	m.SmtpPort = types.StringValue(cfg.SmtpPort)
	m.SmtpFrom = types.StringValue(cfg.SmtpFrom)
	m.SmtpUser = types.StringValue(cfg.SmtpUser)
	m.SmtpPassword = types.StringValue(cfg.SmtpPassword)
	m.SmtpTls = types.StringValue(cfg.SmtpTls)
	m.SmtpSkipCertVerify = types.StringValue(cfg.SmtpSkipCertVerify)

	m.EmailOneTimeAccessAsAdminEnabled = types.StringPointerValue(cfg.EmailOneTimeAccessAsAdminEnabled)
	m.EmailOneTimeAccessAsUnauthenticatedEnabled = types.StringPointerValue(cfg.EmailOneTimeAccessAsUnauthenticatedEnabled)
	m.EmailApiKeyExpirationEnabled = types.StringPointerValue(cfg.EmailApiKeyExpirationEnabled)

	m.LdapEnabled = types.StringValue(cfg.LdapEnabled)
	m.LdapUrl = types.StringValue(cfg.LdapUrl)
	m.LdapBindDn = types.StringValue(cfg.LdapBindDn)
	m.LdapBindPassword = types.StringValue(cfg.LdapBindPassword)
	m.LdapBase = types.StringValue(cfg.LdapBase)
	m.LdapUserSearchFilter = types.StringValue(cfg.LdapUserSearchFilter)
	m.LdapUserGroupSearchFilter = types.StringValue(cfg.LdapUserGroupSearchFilter)
	m.LdapSkipCertVerify = types.StringValue(cfg.LdapSkipCertVerify)
	m.LdapAttributeUserUniqueIdentifier = types.StringValue(cfg.LdapAttributeUserUniqueIdentifier)
	m.LdapAttributeUserUsername = types.StringValue(cfg.LdapAttributeUserUsername)
	m.LdapAttributeUserEmail = types.StringValue(cfg.LdapAttributeUserEmail)
	m.LdapAttributeUserFirstName = types.StringValue(cfg.LdapAttributeUserFirstName)
	m.LdapAttributeUserLastName = types.StringValue(cfg.LdapAttributeUserLastName)
	m.LdapAttributeUserDisplayName = types.StringValue(cfg.LdapAttributeUserDisplayName)
	m.LdapAttributeUserProfilePicture = types.StringValue(cfg.LdapAttributeUserProfilePicture)
	m.LdapAttributeGroupMember = types.StringValue(cfg.LdapAttributeGroupMember)
	m.LdapAttributeGroupUniqueIdentifier = types.StringValue(cfg.LdapAttributeGroupUniqueIdentifier)
	m.LdapAttributeGroupName = types.StringValue(cfg.LdapAttributeGroupName)
	m.LdapAdminGroupName = types.StringValue(cfg.LdapAdminGroupName)
	m.LdapSoftDeleteUsers = types.StringValue(cfg.LdapSoftDeleteUsers)

	// Null when the server does not have the setting (before 2.17.0).
	m.AutoCreateOIDCClientSecret = types.StringPointerValue(cfg.AutoCreateOIDCClientSecret)

	// Each is null on a server that does not have the key: the booleans from
	// Pocket ID 2.19.0, the modes before it.
	m.EmailLoginNotificationEnabled = types.StringPointerValue(cfg.EmailLoginNotificationEnabled)
	m.EmailLoginNotificationMode = types.StringPointerValue(cfg.EmailLoginNotificationMode)
	m.EmailVerificationEnabled = types.StringPointerValue(cfg.EmailVerificationEnabled)
	m.EmailVerification = types.StringPointerValue(cfg.EmailVerification)

	// Pocket ID 3 settings; null on a server that does not have them.
	m.AutoCreateClientSecret = types.StringPointerValue(cfg.AutoCreateClientSecret)
	m.SmtpEnabled = types.StringPointerValue(cfg.SmtpEnabled)
	m.EmailLoginCodes = types.StringPointerValue(cfg.EmailLoginCodes)
	m.EmailLoginCodesForAdmins = types.StringPointerValue(cfg.EmailLoginCodesForAdmins)
	m.DeviceLoginEnabled = types.StringPointerValue(cfg.DeviceLoginEnabled)
	m.WebauthnAttestation = types.StringPointerValue(cfg.WebauthnAttestation)
	m.LdapAllowProfilePictureOverride = types.StringPointerValue(cfg.LdapAllowProfilePictureOverride)
	m.LdapAttributeUserLanguage = types.StringPointerValue(cfg.LdapAttributeUserLanguage)
	m.EnabledFeatures = types.StringPointerValue(cfg.EnabledFeatures)
}

// mergedString returns the configured value if it is set (known and
// non-null), otherwise the current server-side value. This lets unset
// attributes inherit the existing configuration so that required server-side
// fields are never sent as empty values.
func mergedString(planned types.String, current string) string {
	if planned.IsNull() || planned.IsUnknown() {
		return current
	}
	return planned.ValueString()
}

// modelToApplicationConfig builds the client payload from the configuration,
// merging in the current server values for any attribute that is not set.
//
// The payload starts as a copy of the current server configuration because the
// update endpoint replaces the configuration in full: any field left at its
// zero value is reset server-side. Copying first means a field added to
// client.ApplicationConfig round-trips even before it is listed here.
func modelToApplicationConfig(plan *applicationConfigModel, current *client.ApplicationConfig) *client.ApplicationConfig {
	cfg := *current
	cfg.AppName = mergedString(plan.AppName, current.AppName)
	cfg.SessionDuration = mergedString(plan.SessionDuration, current.SessionDuration)
	cfg.HomePageURL = mergedString(plan.HomePageURL, current.HomePageURL)
	cfg.EmailsVerified = mergedString(plan.EmailsVerified, current.EmailsVerified)
	cfg.DisableAnimations = mergedPointer(plan.DisableAnimations, current.DisableAnimations)
	cfg.AllowOwnAccountEdit = mergedString(plan.AllowOwnAccountEdit, current.AllowOwnAccountEdit)
	cfg.AllowUserSignups = mergedString(plan.AllowUserSignups, current.AllowUserSignups)
	cfg.SignupDefaultUserGroupIDs = mergedString(plan.SignupDefaultUserGroupIDs, current.SignupDefaultUserGroupIDs)
	cfg.SignupDefaultCustomClaims = mergedString(plan.SignupDefaultCustomClaims, current.SignupDefaultCustomClaims)
	cfg.AccentColor = mergedPointer(plan.AccentColor, current.AccentColor)
	cfg.RequireUserEmail = mergedString(plan.RequireUserEmail, current.RequireUserEmail)

	cfg.WebauthnUserVerification = mergedString(plan.WebauthnUserVerification, current.WebauthnUserVerification)
	cfg.WebauthnAllowSyncedPasskeys = mergedString(plan.WebauthnAllowSyncedPasskeys, current.WebauthnAllowSyncedPasskeys)
	cfg.WebauthnAuthenticatorAttachment = mergedString(plan.WebauthnAuthenticatorAttachment, current.WebauthnAuthenticatorAttachment)
	cfg.CIMDURLAllowlist = mergedString(plan.CIMDURLAllowlist, current.CIMDURLAllowlist)

	cfg.SmtpHost = mergedString(plan.SmtpHost, current.SmtpHost)
	cfg.SmtpPort = mergedString(plan.SmtpPort, current.SmtpPort)
	cfg.SmtpFrom = mergedString(plan.SmtpFrom, current.SmtpFrom)
	cfg.SmtpUser = mergedString(plan.SmtpUser, current.SmtpUser)
	cfg.SmtpPassword = mergedString(plan.SmtpPassword, current.SmtpPassword)
	cfg.SmtpTls = mergedString(plan.SmtpTls, current.SmtpTls)
	cfg.SmtpSkipCertVerify = mergedString(plan.SmtpSkipCertVerify, current.SmtpSkipCertVerify)

	cfg.EmailOneTimeAccessAsAdminEnabled = mergedPointer(plan.EmailOneTimeAccessAsAdminEnabled, current.EmailOneTimeAccessAsAdminEnabled)
	cfg.EmailOneTimeAccessAsUnauthenticatedEnabled = mergedPointer(plan.EmailOneTimeAccessAsUnauthenticatedEnabled, current.EmailOneTimeAccessAsUnauthenticatedEnabled)
	cfg.EmailApiKeyExpirationEnabled = mergedPointer(plan.EmailApiKeyExpirationEnabled, current.EmailApiKeyExpirationEnabled)

	cfg.LdapEnabled = mergedString(plan.LdapEnabled, current.LdapEnabled)
	cfg.LdapUrl = mergedString(plan.LdapUrl, current.LdapUrl)
	cfg.LdapBindDn = mergedString(plan.LdapBindDn, current.LdapBindDn)
	cfg.LdapBindPassword = mergedString(plan.LdapBindPassword, current.LdapBindPassword)
	cfg.LdapBase = mergedString(plan.LdapBase, current.LdapBase)
	cfg.LdapUserSearchFilter = mergedString(plan.LdapUserSearchFilter, current.LdapUserSearchFilter)
	cfg.LdapUserGroupSearchFilter = mergedString(plan.LdapUserGroupSearchFilter, current.LdapUserGroupSearchFilter)
	cfg.LdapSkipCertVerify = mergedString(plan.LdapSkipCertVerify, current.LdapSkipCertVerify)
	cfg.LdapAttributeUserUniqueIdentifier = mergedString(plan.LdapAttributeUserUniqueIdentifier, current.LdapAttributeUserUniqueIdentifier)
	cfg.LdapAttributeUserUsername = mergedString(plan.LdapAttributeUserUsername, current.LdapAttributeUserUsername)
	cfg.LdapAttributeUserEmail = mergedString(plan.LdapAttributeUserEmail, current.LdapAttributeUserEmail)
	cfg.LdapAttributeUserFirstName = mergedString(plan.LdapAttributeUserFirstName, current.LdapAttributeUserFirstName)
	cfg.LdapAttributeUserLastName = mergedString(plan.LdapAttributeUserLastName, current.LdapAttributeUserLastName)
	cfg.LdapAttributeUserDisplayName = mergedString(plan.LdapAttributeUserDisplayName, current.LdapAttributeUserDisplayName)
	cfg.LdapAttributeUserProfilePicture = mergedString(plan.LdapAttributeUserProfilePicture, current.LdapAttributeUserProfilePicture)
	cfg.LdapAttributeGroupMember = mergedString(plan.LdapAttributeGroupMember, current.LdapAttributeGroupMember)
	cfg.LdapAttributeGroupUniqueIdentifier = mergedString(plan.LdapAttributeGroupUniqueIdentifier, current.LdapAttributeGroupUniqueIdentifier)
	cfg.LdapAttributeGroupName = mergedString(plan.LdapAttributeGroupName, current.LdapAttributeGroupName)
	cfg.LdapAdminGroupName = mergedString(plan.LdapAdminGroupName, current.LdapAdminGroupName)
	cfg.LdapSoftDeleteUsers = mergedString(plan.LdapSoftDeleteUsers, current.LdapSoftDeleteUsers)

	// applyConfig refuses a planned value the server has no key for, so a
	// value is only ever sent to a server that reported the key.
	if !plan.AutoCreateOIDCClientSecret.IsNull() && !plan.AutoCreateOIDCClientSecret.IsUnknown() {
		value := plan.AutoCreateOIDCClientSecret.ValueString()
		cfg.AutoCreateOIDCClientSecret = &value
	}

	// The e-mail toggles and their 2.19.0 replacements are sent only to a
	// server that reported the key (applyConfig refuses a planned value for
	// any other), so an old key is never sent to 2.19.0 or later and a new
	// one never to an older server. A configured value overrides; an unset
	// one keeps the server's.
	cfg.EmailLoginNotificationEnabled = mergedPointer(plan.EmailLoginNotificationEnabled, current.EmailLoginNotificationEnabled)
	cfg.EmailLoginNotificationMode = mergedPointer(plan.EmailLoginNotificationMode, current.EmailLoginNotificationMode)
	cfg.EmailVerificationEnabled = mergedPointer(plan.EmailVerificationEnabled, current.EmailVerificationEnabled)
	cfg.EmailVerification = mergedPointer(plan.EmailVerification, current.EmailVerification)
	if current.EmailLoginNotificationMode != nil {
		cfg.EmailLoginNotificationEnabled = nil
	}
	// Pocket ID 3 settings: sent only to a server that reported them
	// (applyConfig refuses a planned value for any other).
	cfg.AutoCreateClientSecret = mergedPointer(plan.AutoCreateClientSecret, current.AutoCreateClientSecret)
	cfg.SmtpEnabled = mergedPointer(plan.SmtpEnabled, current.SmtpEnabled)
	cfg.EmailLoginCodes = mergedPointer(plan.EmailLoginCodes, current.EmailLoginCodes)
	cfg.EmailLoginCodesForAdmins = mergedPointer(plan.EmailLoginCodesForAdmins, current.EmailLoginCodesForAdmins)
	cfg.DeviceLoginEnabled = mergedPointer(plan.DeviceLoginEnabled, current.DeviceLoginEnabled)
	cfg.WebauthnAttestation = mergedPointer(plan.WebauthnAttestation, current.WebauthnAttestation)
	cfg.LdapAllowProfilePictureOverride = mergedPointer(plan.LdapAllowProfilePictureOverride, current.LdapAllowProfilePictureOverride)
	cfg.LdapAttributeUserLanguage = mergedPointer(plan.LdapAttributeUserLanguage, current.LdapAttributeUserLanguage)
	cfg.EnabledFeatures = mergedPointer(plan.EnabledFeatures, current.EnabledFeatures)

	if current.EmailVerification != nil {
		cfg.EmailVerificationEnabled = nil
	}

	return &cfg
}

// mergedPointer is mergedString for a setting only some servers have: nil
// (not sent) when the server did not report it and nothing is configured.
func mergedPointer(planned types.String, current *string) *string {
	if planned.IsNull() || planned.IsUnknown() {
		return current
	}
	value := planned.ValueString()
	return &value
}

// emailVerificationRequiredProblems names what stops email_verification
// "required" from being stored (Pocket ID's email_verification validator): user
// e-mail addresses are required, are not trusted as verified by default, and
// an SMTP host and sender address exist to send the verification link. A nil
// argument is a value that is not known and so not checked.
func emailVerificationRequiredProblems(requireUserEmail, emailsVerified, smtpHost, smtpFrom *string) []string {
	var problems []string
	if requireUserEmail != nil && *requireUserEmail != "true" {
		problems = append(problems, `require_user_email must be "true"`)
	}
	if emailsVerified != nil && *emailsVerified != "false" {
		problems = append(problems, `emails_verified must be "false"`)
	}
	if smtpHost != nil && *smtpHost == "" {
		problems = append(problems, "smtp_host must be set")
	}
	if smtpFrom != nil && *smtpFrom == "" {
		problems = append(problems, "smtp_from must be set")
	}
	return problems
}

// smtpProblems names what Pocket ID 3 refuses about the merged e-mail
// settings: e-mail verification or login codes without smtp_enabled, and
// smtp_enabled without an SMTP host and sender. Servers without smtpEnabled
// are not checked.
func smtpProblems(cfg *client.ApplicationConfig) []string {
	if cfg.SmtpEnabled == nil {
		return nil
	}
	var problems []string
	if *cfg.SmtpEnabled != "true" {
		if cfg.EmailVerification != nil && *cfg.EmailVerification != "disabled" {
			problems = append(problems, `email_verification other than "disabled" needs smtp_enabled "true"`)
		}
		if cfg.EmailLoginCodes != nil && *cfg.EmailLoginCodes != "disabled" {
			problems = append(problems, `email_login_codes other than "disabled" needs smtp_enabled "true"`)
		}
		return problems
	}
	if cfg.SmtpHost == "" {
		problems = append(problems, `smtp_enabled "true" needs smtp_host`)
	}
	if cfg.SmtpFrom == "" {
		problems = append(problems, `smtp_enabled "true" needs smtp_from`)
	}
	return problems
}

// appConfigModelValue returns the model's value for a setting's attribute.
func appConfigModelValue(m *applicationConfigModel, attribute string) types.String {
	value := reflect.ValueOf(m).Elem()
	for i := 0; i < value.NumField(); i++ {
		if value.Type().Field(i).Tag.Get("tfsdk") == attribute {
			if s, ok := value.Field(i).Interface().(types.String); ok {
				return s
			}
		}
	}
	return types.StringNull()
}

// appConfigUnsupportedSettings names the version-dependent settings that plan
// sets (known, not null) although the server did not report their keys.
func appConfigUnsupportedSettings(plan *applicationConfigModel, current *client.ApplicationConfig) []appConfigSetting {
	var unsupported []appConfigSetting
	for _, setting := range appConfigSettings {
		if !setting.versionDependent() {
			continue
		}
		value := appConfigModelValue(plan, setting.attribute)
		if value.IsNull() || value.IsUnknown() || appConfigKeyReported(current, setting.key) {
			continue
		}
		unsupported = append(unsupported, setting)
	}
	return unsupported
}

// Metadata returns the resource type name.
func (r *applicationConfigResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_application_config"
}

// Schema defines the schema for the resource.
func (r *applicationConfigResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	defer func() { resp.Schema = valuefree.ResourceSchema(resp.Schema) }()
	attributes := map[string]schema.Attribute{
		"id": schema.StringAttribute{
			Description: "Fixed identifier of the application configuration singleton.",
			Computed:    true,
			PlanModifiers: []planmodifier.String{
				stringplanmodifier.UseStateForUnknown(),
			},
		},
	}
	for _, setting := range appConfigSettings {
		description := setting.description()
		validators := []validator.String{appConfigValueValidator{setting: setting}}
		for _, secret := range appConfigSecrets {
			if secret.attribute == setting.attribute {
				description += secret.plainDescription()
				validators = append(validators, secret.plainValidator())
			}
		}
		attributes[setting.attribute] = schema.StringAttribute{
			Description:        description,
			Optional:           true,
			Computed:           true,
			Sensitive:          setting.sensitive,
			DeprecationMessage: setting.deprecation(),
			Validators:         validators,
			// Unset means "keep the server's value": an update of other
			// settings plans it unchanged instead of unknown.
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		}
	}
	for _, secret := range appConfigSecrets {
		for name, attribute := range secret.schemaAttributes() {
			attributes[name] = attribute
		}
	}
	resp.Schema = schema.Schema{
		Description: "Manages the global application configuration of a Pocket-ID instance.",
		MarkdownDescription: "Manages the global application configuration of a Pocket-ID instance. This is a singleton resource: only one should exist per instance. Any attribute left unset inherits the current server-side value, and removing the resource from configuration leaves the live configuration untouched. " +
			"Every update reads the current configuration and writes all of it back (Pocket ID replaces the whole configuration and offers no conditional write), " +
			"so a change made by someone else between that read and that write, a password rotation included, is overwritten.",
		Attributes: attributes,
	}
}

// Configure adds the provider configured client to the resource.
func (r *applicationConfigResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *client.Client, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}

	r.client = c
}

// ModifyPlan plans a secret's plain attribute as null while its write-only
// input is used, and refuses, at plan time, a version-dependent setting that
// is configured for a server older than the setting. Without a configured
// client (provider settings not yet known) that check runs before the update.
func (r *applicationConfigResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	for _, secret := range appConfigSecrets {
		resp.Diagnostics.Append(secret.planWriteOnlyMode(ctx, req.Config, &resp.Plan)...)
	}
	resp.Diagnostics.Append(planEmailVerificationRequired(ctx, req.Config)...)
	if resp.Diagnostics.HasError() || r.client == nil {
		return
	}
	version, versionRead := "", false
	for _, setting := range appConfigSettings {
		if !setting.versionDependent() {
			continue
		}
		var configured types.String
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(setting.attribute), &configured)...)
		if resp.Diagnostics.HasError() {
			return
		}
		if configured.IsNull() || configured.IsUnknown() {
			continue
		}
		if !versionRead {
			var err error
			version, err = r.client.GetCurrentVersion(ctx)
			if err != nil {
				resp.Diagnostics.AddAttributeError(path.Root(setting.attribute), "Could not check the Pocket ID version",
					fmt.Sprintf("%s depends on the Pocket ID version, and the server's version could not be read: %s", setting.attribute, err))
				return
			}
			versionRead = true
		}
		// A server without the version endpoint (before 2.3.0) is older
		// than every version a setting needs.
		if setting.supportedOn(version) {
			continue
		}
		resp.Diagnostics.AddAttributeError(path.Root(setting.attribute), "Setting not supported by this Pocket ID",
			setting.unsupportedDetail(version, false))
	}
}

// applyConfig reads the server's current configuration, sends it back with
// the configured values over it, and writes the result into plan.
//
// Only attributes set in config are sent as planned. Every other key is sent
// with the value the server holds right now, so a setting changed outside
// Terraform after the plan was made is kept, not reverted by a change the plan
// did not show. The GET and the PUT are still two requests and Pocket ID has
// no conditional write: a change made between them is overwritten. Such a
// setting's planned value (from state) stays in state
// until the next refresh, as Terraform requires; the next refresh records the
// server's value, without a planned change because it is not configured.
//
// writeOnly holds the write-only secret values to send, by attribute (see
// appConfigWriteOnlyValues); every other secret is sent as configured through
// its plain attribute, or else as the server holds it.
func (r *applicationConfigResource) applyConfig(ctx context.Context, config, plan *applicationConfigModel, writeOnly map[string]string, diags *diag.Diagnostics) {
	current, err := r.client.GetApplicationConfig(ctx)
	if err != nil {
		diags.AddError(
			"Error reading application configuration",
			"Could not read current application configuration: "+err.Error(),
		)
		return
	}

	for _, setting := range appConfigUnsupportedSettings(config, current) {
		diags.AddAttributeError(
			path.Root(setting.attribute),
			"Setting not supported by this Pocket ID",
			setting.unreportedDetail(),
		)
	}
	if diags.HasError() {
		return
	}

	if unread := appConfigUnreportedCarried(config, current, writeOnly); len(unread) > 0 {
		diags.AddError(
			"Incomplete application configuration",
			"Pocket ID's current configuration did not include a value for: "+strings.Join(unread, ", ")+
				". The update replaces the whole configuration, so it would have reset those settings; nothing was changed. Set them in the configuration, or check the server.",
		)
		return
	}

	payload := modelToApplicationConfig(config, current)
	if payload.EmailVerification != nil && *payload.EmailVerification == "required" {
		if problems := emailVerificationRequiredProblems(&payload.RequireUserEmail, &payload.EmailsVerified, &payload.SmtpHost, &payload.SmtpFrom); len(problems) > 0 {
			diags.AddAttributeError(path.Root("email_verification"), "email_verification \"required\" is not possible",
				"Pocket ID refuses email_verification \"required\" unless "+strings.Join(problems, ", ")+". Nothing was changed.")
			return
		}
	}
	if problems := smtpProblems(payload); len(problems) > 0 {
		diags.AddAttributeError(path.Root("smtp_enabled"), "E-mail settings need SMTP",
			"Pocket ID refuses this configuration: "+strings.Join(problems, "; ")+". Nothing was changed.")
		return
	}
	for _, secret := range appConfigSecrets {
		if value, ok := writeOnly[secret.attribute]; ok {
			*secret.server(payload) = value
		}
	}

	tflog.Debug(ctx, "Updating application configuration")

	updated, err := r.client.UpdateApplicationConfig(ctx, payload)
	if err != nil {
		diags.AddError(
			"Error updating application configuration",
			"Could not update application configuration: "+err.Error(),
		)
		return
	}

	if missing := appConfigUnreportedSent(payload, updated); len(missing) > 0 {
		diags.AddError(
			"Incomplete application configuration",
			"Pocket ID accepted the update, but its response did not include a value for: "+strings.Join(missing, ", ")+
				". Its configuration has changed; refresh to see what it holds.",
		)
		return
	}
	if unstored := appConfigUnstoredSettings(current, payload, updated); len(unstored) > 0 {
		diags.AddError(
			"Pocket ID stored different application settings",
			"Pocket ID accepted the update but did not store the value the provider sent for: "+strings.Join(unstored, ", ")+
				". Its configuration has changed; refresh to see what it holds, and check those values.",
		)
		return
	}

	var stored applicationConfigModel
	applicationConfigToModel(updated, &stored)
	planned := make([]types.String, len(appConfigSecrets))
	for i, secret := range appConfigSecrets {
		planned[i] = *secret.plain(plan)
	}
	appConfigFillUnplanned(plan, &stored)
	for i, secret := range appConfigSecrets {
		// A planned secret is what was sent and stored (or, unconfigured,
		// the value from state). One planned unknown was never configured
		// or tracked: it stays out of state rather than taking the
		// server's. One planned null uses the write-only input.
		if planned[i].IsUnknown() {
			planned[i] = types.StringNull()
		}
		*secret.plain(plan) = planned[i]
	}
}

// appConfigUnstoredSettings names the settings whose value the update changed
// but the server did not store as sent (by attribute, or by key for a setting
// this provider has no attribute for). No value is included: some are
// secrets.
func appConfigUnstoredSettings(current, sent, updated *client.ApplicationConfig) []string {
	before, request, after := current.Values(), sent.Values(), updated.Values()
	var unstored []string
	for key, value := range request {
		if (current.Reported(key) && value == before[key]) || value == after[key] {
			continue
		}
		// Pocket ID 3 reports a secret it holds only as a marker.
		if appConfigSecretKey(key) && value != "" && after[key] == client.RedactedSecret {
			continue
		}
		unstored = append(unstored, appConfigSettingName(key))
	}
	sort.Strings(unstored)
	return unstored
}

// appConfigSecretKey reports whether key is one of the secret settings.
func appConfigSecretKey(key string) bool {
	return key == "smtpPassword" || key == "ldapBindPassword"
}

// appConfigSettingName is the attribute for key, or key itself for a setting
// this provider has no attribute for.
func appConfigSettingName(key string) string {
	for _, setting := range appConfigSettings {
		if setting.key == key {
			return setting.attribute
		}
	}
	return key
}

// appConfigUnreportedCarried names the settings an update would send back
// with the server's current value although the server did not report one:
// not configured, not a write-only value being sent, and not reported as a
// string. Sending "" for them would reset them (a password would be cleared).
// A version-dependent setting the server did not report is not sent at all.
func appConfigUnreportedCarried(config *applicationConfigModel, current *client.ApplicationConfig, writeOnly map[string]string) []string {
	var unread []string
	for _, setting := range appConfigSettings {
		if setting.versionDependent() || current.Reported(setting.key) {
			continue
		}
		if _, sent := writeOnly[setting.attribute]; sent {
			continue
		}
		if value := appConfigModelValue(config, setting.attribute); !value.IsNull() && !value.IsUnknown() {
			continue
		}
		unread = append(unread, setting.attribute)
	}
	sort.Strings(unread)
	return unread
}

// appConfigUnreportedSent names the settings the update sent that the
// server's response did not report.
func appConfigUnreportedSent(sent, updated *client.ApplicationConfig) []string {
	var missing []string
	for key := range sent.Values() {
		if !updated.Reported(key) {
			missing = append(missing, appConfigSettingName(key))
		}
	}
	sort.Strings(missing)
	return missing
}

// appConfigFillUnplanned sets every planned value that is unknown (or null)
// to the server's. A known planned value stays: for a configured attribute it
// is what was sent and stored, otherwise it is the value from state the plan
// showed.
func appConfigFillUnplanned(plan, stored *applicationConfigModel) {
	planValue := reflect.ValueOf(plan).Elem()
	storedValue := reflect.ValueOf(stored).Elem()
	for i := 0; i < planValue.NumField(); i++ {
		value, ok := planValue.Field(i).Interface().(types.String)
		if !ok || (!value.IsUnknown() && !value.IsNull()) {
			continue
		}
		planValue.Field(i).Set(storedValue.Field(i))
	}
}

// Create creates the resource and sets the initial Terraform state.
func (r *applicationConfigResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config applicationConfigModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	writeOnly, err := appConfigWriteOnlyValues(&config, &plan, nil)
	if err != nil {
		resp.Diagnostics.AddError("Missing write-only value", err.Error())
		return
	}
	r.applyConfig(ctx, &config, &plan, writeOnly, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Read refreshes the Terraform state with the latest data.
func (r *applicationConfigResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state applicationConfigModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Reading application configuration")

	cfg, err := r.client.GetApplicationConfig(ctx)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error reading application configuration",
			"Could not read application configuration: "+err.Error(),
		)
		return
	}

	prior := make([]types.String, len(appConfigSecrets))
	for i, secret := range appConfigSecrets {
		prior[i] = *secret.plain(&state)
	}
	applicationConfigToModel(cfg, &state)
	for i, secret := range appConfigSecrets {
		*secret.plain(&state) = secret.forState(prior[i], &state, *secret.server(cfg))
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update updates the resource and sets the updated Terraform state on success.
func (r *applicationConfigResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, config, prior applicationConfigModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}

	writeOnly, err := appConfigWriteOnlyValues(&config, &plan, &prior)
	if err != nil {
		resp.Diagnostics.AddError("Missing write-only value", err.Error())
		return
	}
	r.applyConfig(ctx, &config, &plan, writeOnly, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete removes the resource from state. The application configuration is a
// singleton that always exists, so the live configuration is left untouched.
func (r *applicationConfigResource) Delete(ctx context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
	tflog.Info(ctx, "Removing application configuration from state; the live Pocket-ID configuration is left unchanged")
}

// ImportState imports the singleton application configuration into Terraform.
func (r *applicationConfigResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// planEmailVerificationRequired refuses, at plan time, email_verification
// "required" together with a configured value that rules it out. Values that
// are not configured are the server's and are checked before the update.
func planEmailVerificationRequired(ctx context.Context, config tfsdk.Config) diag.Diagnostics {
	var diags diag.Diagnostics
	var mode types.String
	diags.Append(config.GetAttribute(ctx, path.Root("email_verification"), &mode)...)
	if diags.HasError() || mode.IsNull() || mode.IsUnknown() || mode.ValueString() != "required" {
		return diags
	}
	configured := func(attribute string) *string {
		var value types.String
		diags.Append(config.GetAttribute(ctx, path.Root(attribute), &value)...)
		if value.IsNull() || value.IsUnknown() {
			return nil
		}
		text := value.ValueString()
		return &text
	}
	problems := emailVerificationRequiredProblems(configured("require_user_email"), configured("emails_verified"), configured("smtp_host"), configured("smtp_from"))
	if len(problems) > 0 {
		diags.AddAttributeError(path.Root("email_verification"), "email_verification \"required\" is not possible",
			"Pocket ID refuses email_verification \"required\" unless "+strings.Join(problems, ", ")+".")
	}
	return diags
}
