// Package integrations installs third-party apps (Slack) into a workspace and
// keeps their credentials encrypted at rest.
package integrations

import (
	"context"
	"errors"
	"net/url"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
)

// ProviderSlack is the provider name stored on Slack integrations.
const ProviderSlack = "slack"

// Authorizer is the part of *authz.Authorizer the service uses.
type Authorizer interface {
	Can(ctx context.Context, p auth.Principal, action authz.Action, r authz.Resource) error
}

// Health values. A revoked integration is not called again until it is
// reinstalled.
const (
	HealthHealthy = "healthy"
	HealthRevoked = "revoked"
)

// Integration is an installed app. It never carries the token.
type Integration struct {
	ID           uuid.UUID
	WorkspaceID  uuid.UUID
	Provider     string
	ExternalID   string
	ExternalName string
	BotUserID    string
	Scopes       string
	Health       string
	InstalledBy  uuid.UUID
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Stored is an Integration with its encrypted token, for code that must use
// the token.
type Stored struct {
	Integration
	TokenCiphertext []byte
}

// NewIntegration is an install to store. TokenCiphertext is Cipher output.
type NewIntegration struct {
	WorkspaceID     uuid.UUID
	Provider        string
	ExternalID      string
	ExternalName    string
	BotUserID       string
	Scopes          string
	TokenCiphertext []byte
	InstalledBy     uuid.UUID
}

// Install is what Slack returns when an authorization code is exchanged.
type Install struct {
	TeamID      string
	TeamName    string
	BotUserID   string
	Scope       string
	AccessToken string
}

// Slack is Slack's HTTP API as far as installing needs it. Tests use a fake.
type Slack interface {
	// AuthorizeURL is where the browser is sent to approve the app.
	AuthorizeURL(state string) string
	// ExchangeCode trades an authorization code for the bot token.
	ExchangeCode(ctx context.Context, code string) (Install, error)
	// Revoke invalidates a bot token.
	Revoke(ctx context.Context, token string) error
}

// MappingKind says what a Mapping links.
type MappingKind string

// Mapping kinds.
const (
	KindChannel MappingKind = "channel"
	KindUser    MappingKind = "user"
)

// Mode is how a mapped channel behaves.
type Mode string

// Channel mapping modes. Mirror copies messages across; trigger lets a
// message in the Slack channel start work in the conversation.
const (
	ModeMirror  Mode = "mirror"
	ModeTrigger Mode = "trigger"
)

// Mapping links a provider entity to a platform entity of one integration:
// a Slack channel to a conversation (with a Mode), or a Slack user to a
// workspace member (no Mode). ExternalID comes from the provider and grants
// nothing by itself.
type Mapping struct {
	ID             uuid.UUID
	IntegrationID  uuid.UUID
	WorkspaceID    uuid.UUID
	Kind           MappingKind
	ExternalID     string
	ConversationID *uuid.UUID
	UserID         *uuid.UUID
	Mode           Mode
	CreatedBy      uuid.UUID
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// MappingInput is a request to create a mapping, before validation.
type MappingInput struct {
	Kind           string
	ExternalID     string
	ConversationID *uuid.UUID
	UserID         *uuid.UUID
	Mode           string
}

// NewMapping is a validated mapping to store.
type NewMapping struct {
	IntegrationID  uuid.UUID
	WorkspaceID    uuid.UUID
	Kind           MappingKind
	ExternalID     string
	ConversationID *uuid.UUID
	UserID         *uuid.UUID
	Mode           Mode
	CreatedBy      uuid.UUID
}

// SlackAPI is Slack's Web API for calls made with a bot token. Outbound uses
// it; tests point it at a fake server.
type SlackAPI interface {
	// Call posts method with params as a bearer token and decodes a
	// successful response into out. It returns a *RateLimitedError when
	// Slack throttles, and ErrTokenRevoked when Slack rejects the token.
	Call(ctx context.Context, token, method string, params url.Values, out any) error
}

// Repository errors.
var (
	ErrNotFound     = errors.New("integrations: not found")
	ErrInvalidState = errors.New("integrations: unknown, used or expired state")
	ErrTeamTaken    = errors.New("integrations: external account installed in another workspace")
	ErrTokenRevoked = errors.New("integrations: slack rejected the bot token")

	ErrMappingExists              = errors.New("integrations: entity already mapped")
	ErrConversationNotInWorkspace = errors.New("integrations: conversation not in the integration's workspace")
	ErrMemberNotInWorkspace       = errors.New("integrations: user not a member of the integration's workspace")
)

// Repository stores integrations and pending OAuth states. Every write that
// changes an integration records its audit entry in the same transaction.
type Repository interface {
	// CreateState stores the hash of a state bound to workspaceID and
	// userID until expiresAt.
	CreateState(ctx context.Context, hash []byte, workspaceID, userID uuid.UUID, expiresAt time.Time) error
	// ConsumeState atomically deletes the state and returns what it was
	// bound to, or ErrInvalidState when it is unknown, used or expired.
	ConsumeState(ctx context.Context, hash []byte) (workspaceID, userID uuid.UUID, err error)
	// Save inserts the integration, or replaces the token of the same
	// external account in the same workspace. It returns ErrTeamTaken when
	// another workspace holds the account.
	Save(ctx context.Context, n NewIntegration) (Integration, error)
	// Get returns integration id with its encrypted token, or ErrNotFound.
	Get(ctx context.Context, id uuid.UUID) (Stored, error)
	// Delete removes integration id and records the audit entry by actorID,
	// or returns ErrNotFound.
	Delete(ctx context.Context, id, actorID uuid.UUID) error
	// MarkRevoked sets integration id's health to revoked and audits the
	// change in the same transaction. An integration already revoked, or
	// one that no longer exists, is a no-op.
	MarkRevoked(ctx context.Context, id uuid.UUID) error
	// CreateMapping stores n and its audit entry. It returns
	// ErrMappingExists when the external entity or the platform entity is
	// already mapped by the integration, ErrConversationNotInWorkspace or
	// ErrMemberNotInWorkspace when the target is not in n.WorkspaceID.
	CreateMapping(ctx context.Context, n NewMapping) (Mapping, error)
	// ListMappings returns the integration's mappings.
	ListMappings(ctx context.Context, integrationID uuid.UUID) ([]Mapping, error)
	// UpdateMappingMode sets the mode of a channel mapping, auditing only a
	// real change, or returns ErrNotFound.
	UpdateMappingMode(ctx context.Context, integrationID, id uuid.UUID, mode Mode, actorID uuid.UUID) (Mapping, error)
	// DeleteMapping removes a mapping and audits it, or returns ErrNotFound.
	DeleteMapping(ctx context.Context, integrationID, id, actorID uuid.UUID) error
}
