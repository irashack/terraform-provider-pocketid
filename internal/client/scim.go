package client

import (
	"context"
	"errors"
	"fmt"
)

// ScimServiceProvider represents a SCIM service provider configuration attached
// to a client in Pocket ID. Pocket ID 3 never returns the token: HasToken says
// whether one is stored.
type ScimServiceProvider struct {
	ID             string  `json:"id,omitempty"`
	Endpoint       string  `json:"endpoint"`
	HasToken       bool    `json:"hasToken"`
	SkipCertVerify bool    `json:"skipCertVerify"`
	Disabled       bool    `json:"disabled"`
	LastSyncedAt   *string `json:"lastSyncedAt,omitempty"`
	CreatedAt      string  `json:"createdAt,omitempty"`
}

// ScimServiceProviderCreateRequest represents a request to create or update a
// SCIM service provider configuration for a client. A nil Token keeps the
// stored token on update (none on create); an empty one removes it.
type ScimServiceProviderCreateRequest struct {
	Endpoint       string  `json:"endpoint"`
	Token          *string `json:"token,omitempty"`
	ClientID       string  `json:"clientId"`
	SkipCertVerify bool    `json:"skipCertVerify"`
	Disabled       bool    `json:"disabled"`
}

// CreateScimServiceProvider creates a new SCIM service provider configuration.
func (c *Client) CreateScimServiceProvider(ctx context.Context, req *ScimServiceProviderCreateRequest) (*ScimServiceProvider, error) {
	if err := c.checkRequestIDs(kindOIDCClient, req.ClientID); err != nil {
		return nil, err
	}
	body, err := c.doRequest(ctx, "POST", "/api/admin/scim/service-provider", req)
	if err != nil {
		return nil, err
	}

	var result ScimServiceProvider
	if err := decodeResult(body, &result); err != nil {
		return nil, err
	}
	if err := c.checkCreatedID("SCIM service provider", "", result.ID); err != nil {
		return nil, fmt.Errorf("SCIM service provider creation returned no usable ID, so no follow-up request uses it; the SCIM service provider may exist: inspect before recovery: %w", unreadResult(err))
	}
	if err := c.checkReturnedText(result.shownTexts()...); err != nil {
		return nil, fmt.Errorf("SCIM service provider creation returned an answer that cannot be used; the SCIM service provider may exist: inspect before recovery: %w", unreadResult(err))
	}

	return &result, nil
}

// GetClientScimServiceProvider retrieves the SCIM service provider configuration
// for a client. The token is never returned.
func (c *Client) GetClientScimServiceProvider(ctx context.Context, clientID string) (*ScimServiceProvider, error) {
	client, err := clientIDSegment(clientID)
	if err != nil {
		return nil, err
	}
	body, err := c.doRequest(ctx, "GET", "/api/admin/clients/"+client+"/scim-service-provider", nil)
	if err != nil {
		return nil, err
	}

	var result ScimServiceProvider
	if err := decodeResponse(body, &result); err != nil {
		return nil, err
	}
	if err := c.checkReturnedID("SCIM service provider", "", result.ID); err != nil {
		return nil, err
	}
	if err := c.checkReturnedText(result.shownTexts()...); err != nil {
		return nil, err
	}

	return &result, nil
}

// UpdateScimServiceProvider updates an existing SCIM service provider configuration.
func (c *Client) UpdateScimServiceProvider(ctx context.Context, id string, req *ScimServiceProviderCreateRequest) (*ScimServiceProvider, error) {
	segment, err := uuidSegment("SCIM service provider", id)
	if err != nil {
		return nil, err
	}
	if err := c.checkRequestIDs(kindOIDCClient, req.ClientID); err != nil {
		return nil, err
	}
	body, err := c.doRequest(ctx, "PUT", "/api/admin/scim/service-provider/"+segment, req)
	if err != nil {
		return nil, err
	}

	var result ScimServiceProvider
	if err := decodeResult(body, &result); err != nil {
		return nil, err
	}
	if err := c.checkReturnedID("SCIM service provider", id, result.ID); err != nil {
		return nil, unreadResult(err)
	}
	if err := c.checkReturnedText(result.shownTexts()...); err != nil {
		return nil, unreadResult(err)
	}

	return &result, nil
}

// DeleteScimServiceProvider deletes a SCIM service provider configuration by ID.
func (c *Client) DeleteScimServiceProvider(ctx context.Context, id string) error {
	segment, err := uuidSegment("SCIM service provider", id)
	if err != nil {
		return err
	}
	_, err = c.doRequest(ctx, "DELETE", "/api/admin/scim/service-provider/"+segment, nil)
	return err
}

// SyncScimServiceProvider runs a synchronization of users and groups to the
// SCIM service provider and returns when it has finished.
//
// Pocket ID runs it inside the request (scimsync handler: "The sync runs
// inline rather than through the actor so the response reports whether it
// succeeded"), so a nil error means every user and group was pushed and the
// provider's lastSyncedAt moved, and a failure of the remote SCIM endpoint
// comes back as an HTTP 500 whose body is not read. Part of the work may
// already be applied when it fails. The POST is never retried, and a sync that
// takes longer than the client's timeout leaves its outcome unknown: the
// server carries on after the client gives up.
func (c *Client) SyncScimServiceProvider(ctx context.Context, id string) error {
	segment, err := uuidSegment("SCIM service provider", id)
	if err != nil {
		return err
	}
	_, err = c.doRequest(ctx, "POST", "/api/admin/scim/service-provider/"+segment+"/sync", nil)
	return err
}

// ErrUnexpectedAnswer marks a successful response that is not the object the
// caller needs, for example an empty object, JSON null, or another object than
// the one asked for. It carries no part of the response.
var ErrUnexpectedAnswer = errors.New("the answer was not the expected object")
