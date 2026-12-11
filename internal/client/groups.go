package client

import (
	"context"
	"fmt"
)

// UserGroup represents a user group in Pocket-ID
type UserGroup struct {
	ID           string        `json:"id,omitempty"`
	Name         string        `json:"name"`
	FriendlyName string        `json:"friendlyName"`
	Notes        string        `json:"notes,omitempty"`
	Users        []User        `json:"users,omitempty"`
	UserCount    int           `json:"userCount,omitempty"`
	CustomClaims []CustomClaim `json:"customClaims,omitempty"`
	LdapID       *string       `json:"ldapId,omitempty"`
	CreatedAt    string        `json:"createdAt,omitempty"`
}

// UserGroupCreateRequest represents a request to create or update a user group
type UserGroupCreateRequest struct {
	Name         string `json:"name"`
	FriendlyName string `json:"friendlyName"`
	// Notes are replaced by every update (Pocket ID 3); "" removes them.
	Notes string `json:"notes"`
}

// CreateUserGroup creates a new user group
func (c *Client) CreateUserGroup(ctx context.Context, group *UserGroupCreateRequest) (*UserGroup, error) {
	body, err := c.doRequest(ctx, "POST", "/api/admin/user-groups", group)
	if err != nil {
		return nil, err
	}

	var result UserGroup
	if err := decodeResult(body, &result); err != nil {
		return nil, err
	}
	if err := c.checkCreatedID("user group", "", result.ID); err != nil {
		return nil, fmt.Errorf("user group creation returned no usable ID, so no follow-up request uses it; the user group may exist: inspect before recovery: %w", unreadResult(err))
	}
	// A new group has no members yet. Members the response lists that fail
	// the ID check are dropped rather than failing a create whose own ID is
	// usable.
	if c.checkUsers(result.Users) != nil {
		result.Users = nil
	}
	// An answer whose text carries the API key is not used; the group exists
	// under its usable ID, which alone is returned so the caller can recover
	// it.
	if err := c.checkReturnedText(result.shownTexts()...); err != nil {
		return &UserGroup{ID: result.ID}, fmt.Errorf("user group %s was created, but its answer cannot be used; only its ID is kept: %w", result.ID, unreadResult(err))
	}

	return &result, nil
}

// GetUserGroup retrieves a user group by ID
func (c *Client) GetUserGroup(ctx context.Context, groupID string) (*UserGroup, error) {
	id, err := uuidSegment("user group", groupID)
	if err != nil {
		return nil, err
	}
	body, err := c.doRequest(ctx, "GET", "/api/admin/user-groups/"+id, nil)
	if err != nil {
		return nil, err
	}

	var result UserGroup
	if err := decodeResponse(body, &result); err != nil {
		return nil, err
	}
	if err := c.checkUserGroup(groupID, &result); err != nil {
		return nil, err
	}

	return &result, nil
}

// UpdateUserGroup updates an existing user group
func (c *Client) UpdateUserGroup(ctx context.Context, groupID string, group *UserGroupCreateRequest) (*UserGroup, error) {
	id, err := uuidSegment("user group", groupID)
	if err != nil {
		return nil, err
	}
	body, err := c.doRequest(ctx, "PUT", "/api/admin/user-groups/"+id, group)
	if err != nil {
		return nil, err
	}

	var result UserGroup
	if err := decodeResult(body, &result); err != nil {
		return nil, err
	}
	if err := c.checkUserGroup(groupID, &result); err != nil {
		return nil, unreadResult(err)
	}

	return &result, nil
}

// DeleteUserGroup deletes a user group
func (c *Client) DeleteUserGroup(ctx context.Context, groupID string) error {
	id, err := uuidSegment("user group", groupID)
	if err != nil {
		return err
	}
	_, err = c.doRequest(ctx, "DELETE", "/api/admin/user-groups/"+id, nil)
	return err
}

// ListUserGroups returns every user group, following all pages of
// GET /api/admin/user-groups (see listAll).
func (c *Client) ListUserGroups(ctx context.Context) ([]UserGroup, error) {
	groups, err := listAll(ctx, c, "user groups", "/api/admin/user-groups", nil, func(group UserGroup) string { return group.ID })
	if err != nil {
		return nil, err
	}
	if err := c.checkUserGroups(groups); err != nil {
		return nil, err
	}
	return groups, nil
}
