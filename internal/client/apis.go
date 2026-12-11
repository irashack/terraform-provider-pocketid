package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// API is a protected resource (an OAuth 2.0 resource server, RFC 8707) that
// Pocket ID issues access tokens for: GET /api/admin/apis/{id} (api.apiResponseDto,
// unchanged from v2.14.0 to v2.17.0).
//
// Resource is the identifier clients send as the resource parameter and that
// becomes the token audience. Pocket ID accepts it only on creation
// (apiCreateDto; apiUpdateDto has no such field) and stores it without
// trailing slashes. Permission IDs stay the same while their key does: client
// grants refer to them.
type API struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Resource    string          `json:"resource"`
	CreatedAt   string          `json:"createdAt"`
	Permissions []APIPermission `json:"permissions"`
	// AllowCIMDClients opens the API to every client registered through a
	// Client ID Metadata Document, for user-delegated access with the
	// permissions marked AllowedForCIMDClients.
	AllowCIMDClients bool `json:"allowCimdClients"`
}

// APIPermission is one permission (scope) of an API.
type APIPermission struct {
	ID   string `json:"id"`
	Key  string `json:"key"`
	Name string `json:"name"`
	// Description is nil when the permission has none; an empty string is
	// kept as one.
	Description           *string `json:"description,omitempty"`
	AllowedForCIMDClients bool    `json:"allowedForCimdClients"`
}

// APICreateRequest is the body of POST /api/admin/apis.
type APICreateRequest struct {
	Name     string `json:"name"`
	Resource string `json:"resource"`
}

// APIUpdateRequest is the body of PUT /api/admin/apis/{id}. The resource identifier
// cannot be changed.
type APIUpdateRequest struct {
	Name string `json:"name"`
}

// APIPermissionInput is one permission in PUT /api/admin/apis/{id}/permissions.
// Description is always sent: an omitted or null description clears it.
type APIPermissionInput struct {
	Key         string  `json:"key"`
	Name        string  `json:"name"`
	Description *string `json:"description"`
}

type apiPermissionsUpdateRequest struct {
	Permissions []APIPermissionInput `json:"permissions"`
}

type apiCIMDAccessRequest struct {
	Enabled       bool     `json:"enabled"`
	PermissionIDs []string `json:"permissionIds"`
}

// APIClientGrant is what one OIDC client may do with one API
// (api.apiClientGrantDto). User-delegated access lets the client request
// tokens for the API on behalf of a signed-in user; client access lets it
// request them for itself with the client credentials grant. Each permission
// list holds permission IDs of that API.
type APIClientGrant struct {
	UserDelegatedAccess        bool     `json:"userDelegatedAccess"`
	ClientAccess               bool     `json:"clientAccess"`
	UserDelegatedPermissionIDs []string `json:"userDelegatedPermissionIds"`
	ClientPermissionIDs        []string `json:"clientPermissionIds"`
}

// IsEmpty reports whether the grant gives nothing. Pocket ID stores no rows
// for such a grant: writing one is the same as removing the client's access.
func (g APIClientGrant) IsEmpty() bool {
	return !g.UserDelegatedAccess && !g.ClientAccess && len(g.UserDelegatedPermissionIDs) == 0 && len(g.ClientPermissionIDs) == 0
}

// ClientAPIGrant is one entry of GET /api/admin/api-access/{clientId}/apis
// (api.clientApiGrantDto): an API the client may reach, the grants written for
// the client, and what it receives through the API's CIMD opt-in. The CIMD
// fields are not a grant to this client; they are managed on the API.
type ClientAPIGrant struct {
	API API `json:"api"`
	APIClientGrant
	CIMDGrantedAccess        bool     `json:"cimdGrantedAccess"`
	CIMDGrantedPermissionIDs []string `json:"cimdGrantedPermissionIds"`
}

// apiKind names an API in identifier errors, as ResourceAPI names it in
// Pocket ID's not-found error (apperror.NotFound("API")).
const apiKind = "API"

// CreateAPI creates an API. Only the name and resource identifier are
// accepted here; permissions and CIMD access are separate requests.
func (c *Client) CreateAPI(ctx context.Context, req *APICreateRequest) (*API, error) {
	body, err := c.doRequest(ctx, "POST", "/api/admin/apis", req)
	if errors.Is(err, ErrResultUnread) {
		return nil, fmt.Errorf("API creation returned an unusable response; the API may exist: inspect before recovery: %w", err)
	}
	if err != nil {
		return nil, err
	}
	// The POST was accepted: whatever is wrong with its answer, the API may
	// exist, so every failure from here wraps ErrResultUnread (and, for an
	// identifier or text that fails its check, ErrInvalidIdentifier).
	result, err := decodeAPI(body)
	if err != nil {
		return nil, fmt.Errorf("API creation returned an unreadable response; the API may exist: inspect before recovery: %w: %w", ErrResultUnread, err)
	}
	if err := c.apiCheckResponse(result, ""); err != nil {
		return nil, fmt.Errorf("API creation returned an unusable response, so no follow-up request uses it; the API may exist: inspect before recovery: %w: %w", ErrResultUnread, err)
	}
	// The resource identifier is the API's chosen, unique name, which
	// Pocket ID stores as sent (without trailing slashes, which the request
	// never has). An answer for another one names an API this create does
	// not own, so no follow-up request may address it.
	if result.Resource != req.Resource {
		return nil, fmt.Errorf("API creation returned another API, so no follow-up request uses it; the API may exist: inspect before recovery: %w", ErrResultUnread)
	}
	return result, nil
}

// containsKey reports whether any value contains the API key this client
// sends. It is false for a nil client or one without a key.
func (c *Client) containsKey(values ...string) bool {
	if c == nil {
		return false
	}
	for _, value := range values {
		if c.reflectsKey(value) {
			return true
		}
	}
	return false
}

// ContainsAPIKey reports whether any of the values contains the API key this
// client authenticates with. Callers use it to refuse configured text or an
// import ID that carries the credential before anything is sent, logged or
// printed; the value itself must never be echoed.
func (c *Client) ContainsAPIKey(values ...string) bool {
	return c.containsKey(values...)
}

// CheckAPIIdentifier checks an API ID that did not come from a response (an
// import ID, configuration or state) before it enters a request, a log line or
// a diagnostic: a UUID that does not contain the API key this client sends.
// The error is fixed text and never includes the value.
func (c *Client) CheckAPIIdentifier(id string) error {
	return c.ValidateIdentifier(apiKind, id)
}

// CheckClientIdentifier is CheckAPIIdentifier for an OIDC client ID, which
// must also follow Pocket ID's rule for client IDs (ValidateClientID).
func (c *Client) CheckClientIdentifier(id string) error {
	return c.ValidateIdentifier(kindOIDCClient, id)
}

// apiSegment returns an API ID escaped for use as one path segment after
// CheckAPIIdentifier.
func (c *Client) apiSegment(id string) (string, error) {
	if err := c.CheckAPIIdentifier(id); err != nil {
		return "", err
	}
	return url.PathEscape(id), nil
}

// clientSegment is apiSegment for an OIDC client ID.
func (c *Client) clientSegment(id string) (string, error) {
	if err := c.CheckClientIdentifier(id); err != nil {
		return "", err
	}
	return url.PathEscape(id), nil
}

// apiCheckResponse checks an API the server returned: every identifier (its
// own ID, equal to addressed when the request addressed it, and its
// permissions' IDs) and every string field that reaches non-sensitive state or
// a diagnostic (name, resource identifier, creation time, and each permission's
// key, name and description) must not contain the API key.
func (c *Client) apiCheckResponse(api *API, addressed string) error {
	if err := c.checkReturnedID(apiKind, addressed, api.ID); err != nil {
		return err
	}
	texts := []string{api.Name, api.Resource, api.CreatedAt}
	for i := range api.Permissions {
		p := &api.Permissions[i]
		if err := c.checkReturnedID("API permission", "", p.ID); err != nil {
			return err
		}
		texts = append(texts, p.Key, p.Name)
		if p.Description != nil {
			texts = append(texts, *p.Description)
		}
	}
	if c.containsKey(texts...) {
		return fmt.Errorf("%w: a text field of the API in the response contains the API key this provider sent", ErrInvalidIdentifier)
	}
	return nil
}

// apiCheckPermissionIDs checks the permission IDs of a grant.
func (c *Client) apiCheckPermissionIDs(lists ...[]string) error {
	for _, ids := range lists {
		for _, id := range ids {
			if err := c.checkReturnedID("API permission", "", id); err != nil {
				return err
			}
		}
	}
	return nil
}

// decodeCheckedAPI decodes an API the server returned for the addressed ID
// and checks it (apiCheckResponse). For a mutation the server accepted, an
// unusable response is an unread result, not a refusal: the change may have
// been made.
func (c *Client) decodeCheckedAPI(body []byte, addressed string, mutation bool) (*API, error) {
	api, err := decodeAPI(body)
	if err != nil {
		if mutation {
			return nil, fmt.Errorf("API %s: %w: %w", addressed, ErrResultUnread, err)
		}
		return nil, err
	}
	if err := c.apiCheckResponse(api, addressed); err != nil {
		if mutation {
			return nil, fmt.Errorf("API %s: %w: %w", addressed, ErrResultUnread, err)
		}
		return nil, err
	}
	return api, nil
}

// GetAPI reads an API with its permissions. A missing API is reported as
// IsNotFound(err, ResourceAPI).
func (c *Client) GetAPI(ctx context.Context, id string) (*API, error) {
	segment, err := c.apiSegment(id)
	if err != nil {
		return nil, err
	}
	body, err := c.doRequest(ctx, "GET", "/api/admin/apis/"+segment, nil)
	if err != nil {
		return nil, err
	}
	return c.decodeCheckedAPI(body, id, false)
}

// UpdateAPI renames an API and returns it as the server holds it afterwards.
func (c *Client) UpdateAPI(ctx context.Context, id string, req *APIUpdateRequest) (*API, error) {
	segment, err := c.apiSegment(id)
	if err != nil {
		return nil, err
	}
	body, err := c.doRequest(ctx, "PUT", "/api/admin/apis/"+segment, req)
	if err != nil {
		return nil, err
	}
	return c.decodeCheckedAPI(body, id, true)
}

// DeleteAPI deletes an API. Pocket ID deletes its permissions and every
// client's grants on it with it.
func (c *Client) DeleteAPI(ctx context.Context, id string) error {
	segment, err := c.apiSegment(id)
	if err != nil {
		return err
	}
	_, err = c.doRequest(ctx, "DELETE", "/api/admin/apis/"+segment, nil)
	return err
}

// ListAPIs returns every API, following all pages of GET /api/admin/apis (see
// listAll). The identifiers of every entry are checked (apiCheckResponse); an
// entry that fails fails the list, and no value of it is quoted.
func (c *Client) ListAPIs(ctx context.Context) ([]API, error) {
	apis, err := listAll(ctx, c, "APIs", "/api/admin/apis", nil, func(api API) string { return api.ID })
	if err != nil {
		return nil, err
	}
	for i := range apis {
		if err := c.apiCheckResponse(&apis[i], ""); err != nil {
			return nil, fmt.Errorf("listing APIs: %w", err)
		}
	}
	return apis, nil
}

// UpdateAPIPermissions replaces the full permission set of an API and returns
// the API as the server holds it afterwards. Pocket ID matches permissions by
// key (Service.UpdatePermissions): a kept key keeps its ID, its grants and its
// CIMD flag, with its name and description replaced; a removed key is deleted
// together with every client's grant of it; a new key gets a new ID. An empty
// or nil list is sent as [] and removes every permission.
func (c *Client) UpdateAPIPermissions(ctx context.Context, id string, permissions []APIPermissionInput) (*API, error) {
	segment, err := c.apiSegment(id)
	if err != nil {
		return nil, err
	}
	if permissions == nil {
		permissions = []APIPermissionInput{}
	}
	body, err := c.doRequest(ctx, "PUT", "/api/admin/apis/"+segment+"/permissions", apiPermissionsUpdateRequest{Permissions: permissions})
	if err != nil {
		return nil, err
	}
	return c.decodeCheckedAPI(body, id, true)
}

// UpdateAPICIMDAccess sets whether clients registered through a Client ID
// Metadata Document may reach the API, and which of its permissions they may
// request, replacing both. Pocket ID ignores permission IDs that are not the
// API's own without an error (Service.SetCIMDAccess), so a caller compares the
// returned API with what it asked for. A nil list is sent as [].
func (c *Client) UpdateAPICIMDAccess(ctx context.Context, id string, enabled bool, permissionIDs []string) (*API, error) {
	segment, err := c.apiSegment(id)
	if err != nil {
		return nil, err
	}
	if permissionIDs == nil {
		permissionIDs = []string{}
	}
	body, err := c.doRequest(ctx, "PUT", "/api/admin/apis/"+segment+"/cimd-access", apiCIMDAccessRequest{Enabled: enabled, PermissionIDs: permissionIDs})
	if err != nil {
		return nil, err
	}
	return c.decodeCheckedAPI(body, id, true)
}

// SetAPIClientAccess replaces one client's grant on one API, leaving its
// grants on other APIs and other clients' grants untouched, and returns the
// grant the server stored.
//
// The stored grant can differ from the request without an error
// (Service.SetAPIClientAccess): permission IDs that are not the API's own are
// dropped; a public client gets no client access and no client permissions;
// a granted permission turns on access for its subject type. A grant with
// nothing in it removes the client's access. Callers compare the result with
// what they asked for. Nil lists are sent as []. The PUT is never retried.
//
// A successful response must carry all four grant fields (see
// decodeAPIClientGrant). One that does not (null, {}, a partial object, the
// wrong types, a permission ID that fails the identifier check) is not a
// grant: it is reported as an error wrapping ErrResultUnread, because the
// write may have been applied, and the reason (ErrIncompleteGrantResponse or
// ErrInvalidIdentifier).
func (c *Client) SetAPIClientAccess(ctx context.Context, apiID, clientID string, grant APIClientGrant) (*APIClientGrant, error) {
	path, err := c.apiClientPath(apiID, clientID)
	if err != nil {
		return nil, err
	}
	if grant.UserDelegatedPermissionIDs == nil {
		grant.UserDelegatedPermissionIDs = []string{}
	}
	if grant.ClientPermissionIDs == nil {
		grant.ClientPermissionIDs = []string{}
	}
	body, err := c.doRequest(ctx, "PUT", path, grant)
	if err != nil {
		return nil, err
	}
	applied, err := decodeAPIClientGrant(body)
	if err == nil {
		err = c.apiCheckPermissionIDs(applied.UserDelegatedPermissionIDs, applied.ClientPermissionIDs)
	}
	if err != nil {
		// The PUT was accepted: what it stored is unknown, not empty. The error
		// carries both sentinels: ErrResultUnread, and the reason
		// (ErrIncompleteGrantResponse or ErrInvalidIdentifier).
		return nil, fmt.Errorf("API access of client %s: %w: %w", clientID, ErrResultUnread, err)
	}
	return &applied, nil
}

// RemoveAPIClientAccess removes every grant one client holds on one API. A
// missing API is reported as IsNotFound(err, ResourceAPI) and a missing client
// as IsNotFound(err, ResourceOIDCClient); either way no grant remains, because
// Pocket ID deletes grants together with their API or client. Removing a
// grant that does not exist succeeds.
func (c *Client) RemoveAPIClientAccess(ctx context.Context, apiID, clientID string) error {
	path, err := c.apiClientPath(apiID, clientID)
	if err != nil {
		return err
	}
	_, err = c.doRequest(ctx, "DELETE", path, nil)
	return err
}

// ListClientAPIGrants returns every API the client may reach, with its grants
// (GET /api/admin/api-access/{clientId}/apis; one unpaginated list). A missing
// client is reported as IsNotFound(err, ResourceOIDCClient). An answer that is
// not a list, or whose entries lack the API or the grant fields, is an error
// wrapping ErrIncompleteGrantResponse, never an empty or missing grant.
func (c *Client) ListClientAPIGrants(ctx context.Context, clientID string) ([]ClientAPIGrant, error) {
	segment, err := c.clientSegment(clientID)
	if err != nil {
		return nil, err
	}
	body, err := c.doRequest(ctx, "GET", "/api/admin/api-access/"+segment+"/apis", nil)
	if err != nil {
		return nil, err
	}
	return c.decodeClientAPIGrants(body)
}

// IsOIDCClientPublic reports whether the OIDC client is public, reading only
// that field of GET /api/admin/clients/{id}: a grant on a public client loses
// its client access without an error, so the caller checks first. The client
// being missing is reported as IsNotFound(err, ResourceOIDCClient). An answer
// that is not an object with a boolean isPublic is an error with fixed text
// (the flag is then unknown, and the caller must not assume false); no other
// field is decoded, so nothing else of the answer can fail or leak.
func (c *Client) IsOIDCClientPublic(ctx context.Context, clientID string) (bool, error) {
	segment, err := c.clientSegment(clientID)
	if err != nil {
		return false, err
	}
	body, err := c.doRequest(ctx, "GET", "/api/admin/clients/"+segment, nil)
	if err != nil {
		return false, err
	}
	var fields struct {
		IsPublic *bool `json:"isPublic"`
	}
	if decodeResponse(body, &fields) != nil || fields.IsPublic == nil {
		return false, ErrUndecodableResponse
	}
	return *fields.IsPublic, nil
}

// FindClientAPIGrant returns the grant the client holds on the API, or nil
// when the client's list has no grant written for it (the list may still show
// the API when it reaches it only through CIMD access).
func (c *Client) FindClientAPIGrant(ctx context.Context, clientID, apiID string) (*ClientAPIGrant, error) {
	if err := c.CheckAPIIdentifier(apiID); err != nil {
		return nil, err
	}
	grants, err := c.ListClientAPIGrants(ctx, clientID)
	if err != nil {
		return nil, err
	}
	for i := range grants {
		if sameUUID(grants[i].API.ID, apiID) && !grants[i].IsEmpty() {
			return &grants[i], nil
		}
	}
	return nil, nil
}

func (c *Client) apiClientPath(apiID, clientID string) (string, error) {
	api, err := c.apiSegment(apiID)
	if err != nil {
		return "", err
	}
	client, err := c.clientSegment(clientID)
	if err != nil {
		return "", err
	}
	return "/api/admin/apis/" + api + "/clients/" + client, nil
}

// ErrIncompleteGrantResponse marks a successful response that does not
// describe a grant completely: not the object or list expected, or without the
// fields that say what the client may do. It is a fixed message; the response
// is never quoted.
var ErrIncompleteGrantResponse = errors.New("the response did not describe the API grants completely")

// The fields every grant object carries (api.apiClientGrantDto has no
// omitempty), from v2.14.0 to v2.17.0.
const (
	grantFieldUserAccess = "userDelegatedAccess"
	grantFieldClientAcc  = "clientAccess"
	grantFieldUserIDs    = "userDelegatedPermissionIds"
	grantFieldClientIDs  = "clientPermissionIds"
)

// grantFromFields reads the four grant fields from a decoded JSON object. Each
// must be present: the access flags as booleans, the permission lists as
// arrays of strings. A list may be null, which Go's nil slice encodes as and
// which means no permissions (the server answers [] today). A field that is
// missing, or of another type, makes the object no grant, so that an empty or
// partial object can never read as "access revoked".
func grantFromFields(fields map[string]json.RawMessage) (APIClientGrant, bool) {
	flag := func(name string) (bool, bool) {
		raw, ok := fields[name]
		if !ok {
			return false, false
		}
		var value *bool
		if json.Unmarshal(raw, &value) != nil || value == nil {
			return false, false
		}
		return *value, true
	}
	list := func(name string) ([]string, bool) {
		raw, ok := fields[name]
		if !ok {
			return nil, false
		}
		var elements []*string
		if json.Unmarshal(raw, &elements) != nil {
			return nil, false
		}
		ids := make([]string, 0, len(elements))
		for _, element := range elements {
			if element == nil {
				return nil, false
			}
			ids = append(ids, *element)
		}
		return ids, true
	}
	var g APIClientGrant
	var ok [4]bool
	g.UserDelegatedAccess, ok[0] = flag(grantFieldUserAccess)
	g.ClientAccess, ok[1] = flag(grantFieldClientAcc)
	g.UserDelegatedPermissionIDs, ok[2] = list(grantFieldUserIDs)
	g.ClientPermissionIDs, ok[3] = list(grantFieldClientIDs)
	return g, ok[0] && ok[1] && ok[2] && ok[3]
}

// decodeAPIClientGrant decodes the answer to PUT /api/admin/apis/{id}/clients/{id}
// (api.apiClientGrantDto). Anything that is not an object with all four grant
// fields is an error.
func decodeAPIClientGrant(body []byte) (APIClientGrant, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil {
		return APIClientGrant{}, ErrIncompleteGrantResponse
	}
	grant, ok := grantFromFields(fields)
	if !ok {
		return APIClientGrant{}, ErrIncompleteGrantResponse
	}
	return grant, nil
}

// decodeClientAPIGrants decodes the answer to GET /api/admin/api-access/{clientId}/apis
// (a list of api.clientApiGrantDto, [] when there are none). Every entry must
// name its API and carry the four grant fields; one that does not fails the
// whole read, because it may be the entry that was looked for. Every
// identifier in an entry is checked (apiCheckResponse, apiCheckPermissionIDs).
func (c *Client) decodeClientAPIGrants(body []byte) ([]ClientAPIGrant, error) {
	var entries []json.RawMessage
	if json.Unmarshal(body, &entries) != nil || entries == nil {
		return nil, ErrIncompleteGrantResponse
	}
	grants := make([]ClientAPIGrant, len(entries))
	for i, entry := range entries {
		var fields map[string]json.RawMessage
		if json.Unmarshal(entry, &fields) != nil {
			return nil, ErrIncompleteGrantResponse
		}
		grant, ok := grantFromFields(fields)
		if !ok {
			return nil, ErrIncompleteGrantResponse
		}
		var api API
		if raw, present := fields["api"]; !present || json.Unmarshal(raw, &api) != nil || api.ID == "" {
			return nil, ErrIncompleteGrantResponse
		}
		var cimd struct {
			Access        bool     `json:"cimdGrantedAccess"`
			PermissionIDs []string `json:"cimdGrantedPermissionIds"`
		}
		if json.Unmarshal(entry, &cimd) != nil {
			return nil, ErrIncompleteGrantResponse
		}
		if err := c.apiCheckResponse(&api, ""); err != nil {
			return nil, err
		}
		if err := c.apiCheckPermissionIDs(grant.UserDelegatedPermissionIDs, grant.ClientPermissionIDs, cimd.PermissionIDs); err != nil {
			return nil, err
		}
		grants[i] = ClientAPIGrant{API: api, APIClientGrant: grant, CIMDGrantedAccess: cimd.Access, CIMDGrantedPermissionIDs: cimd.PermissionIDs}
	}
	return grants, nil
}

// decodeAPI decodes an API the server returned. A body that is not the JSON
// expected is the foundation's fixed ErrUndecodableResponse, which repeats
// nothing from the response (Go's own decoding errors can carry a value from
// it, such as a number that overflows its field).
func decodeAPI(body []byte) (*API, error) {
	var result API
	if err := decodeResponse(body, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// Pocket ID's limits for APIs (api.apiCreateDto and apiPermissionInputDto,
// v2.14.0 to v2.17.0). Lengths count Unicode characters, as the server's
// validator does.
const (
	APINameMaxLength                  = 50
	APIResourceMaxLength              = 350
	APIPermissionKeyMaxLength         = 128
	APIPermissionNameMaxLength        = 50
	APIPermissionDescriptionMaxLength = 200
)

// APIResourceProblem applies Pocket ID's rules for an API's resource
// identifier and returns "" when value is acceptable, or what is wrong with
// it. The rules are those of dto.ValidateResourceURI (fosite's
// IsValidResourceIndicatorURI: an absolute URI with no fragment and no
// whitespace, and not a javascript: or data: URI) and the max=350 binding.
// A trailing slash is refused as well: Pocket ID removes trailing slashes
// before storing the identifier (Service.Create), so the stored value would
// differ from the configured one. The server also refuses its own issuer URL,
// which only it knows.
func APIResourceProblem(value string) string {
	switch {
	case value == "":
		return "must not be empty"
	case utf8.RuneCountInString(value) > APIResourceMaxLength:
		return fmt.Sprintf("must be at most %d characters long", APIResourceMaxLength)
	case strings.ContainsFunc(value, unicode.IsSpace):
		return "must not contain whitespace"
	case strings.Contains(value, "#"):
		return "must not contain a fragment (#)"
	case strings.HasSuffix(value, "/"):
		return "must not end with a slash: Pocket ID stores the identifier without trailing slashes"
	}
	u, err := url.Parse(value)
	if err != nil || !u.IsAbs() {
		return "must be an absolute URI with a scheme, such as https://api.example.com"
	}
	switch strings.ToLower(u.Scheme) {
	case "javascript", "data":
		return "must not be a javascript: or data: URI"
	}
	return ""
}

// apiReservedPermissionKeys are the scope and claim names Pocket ID keeps for
// itself (api.isPermissionKeyReserved), compared without regard to case.
var apiReservedPermissionKeys = []string{"openid", "profile", "email", "email_verified", "groups", "offline_access"}

// APIPermissionKeyProblem applies Pocket ID's rules for a permission key and
// returns "" when key is acceptable, or what is wrong with it: 1 to 128
// characters that are valid in an OAuth scope (RFC 6749 scope-token:
// printable ASCII except space, '"' and '\'), and not one of the scope or
// claim names Pocket ID reserves.
func APIPermissionKeyProblem(key string) string {
	if key == "" {
		return "must not be empty"
	}
	if len(key) > APIPermissionKeyMaxLength {
		return fmt.Sprintf("must be at most %d characters long", APIPermissionKeyMaxLength)
	}
	for i := 0; i < len(key); i++ {
		ch := key[i]
		if ch == 0x21 || (ch >= 0x23 && ch <= 0x5B) || (ch >= 0x5D && ch <= 0x7E) {
			continue
		}
		return `must contain only characters that are valid in an OAuth scope: printable ASCII other than space, '"' and '\'`
	}
	for _, reserved := range apiReservedPermissionKeys {
		if strings.EqualFold(key, reserved) {
			// The key is not repeated: validation messages never echo configured text.
			return fmt.Sprintf("is one of the scope or claim names reserved by Pocket ID (in any case: %s)", strings.Join(apiReservedPermissionKeys, ", "))
		}
	}
	return ""
}
