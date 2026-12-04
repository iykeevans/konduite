package integrations

import (
	"context"
	"errors"
	"regexp"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

var externalIDPattern = regexp.MustCompile(`^[A-Z0-9]{2,32}$`)

// CreateMapping links a Slack channel to a conversation or a Slack user to a
// workspace member. The workspace comes from the stored integration, never
// from the request. A channel mapping defaults to mirror mode, the one that
// lets Slack content trigger nothing.
func (s *Service) CreateMapping(ctx context.Context, p auth.Principal, integrationID uuid.UUID, in MappingInput) (Mapping, error) {
	integration, err := s.authorizeIntegration(ctx, p, integrationID)
	if err != nil {
		return Mapping{}, err
	}
	n, err := validateMapping(in)
	if err != nil {
		return Mapping{}, err
	}
	n.IntegrationID = integrationID
	n.WorkspaceID = integration.WorkspaceID
	n.CreatedBy = p.ID
	m, err := s.repo.CreateMapping(ctx, n)
	switch {
	case errors.Is(err, ErrMappingExists):
		return Mapping{}, errs.Conflict("that entity is already mapped by this integration")
	case errors.Is(err, ErrConversationNotInWorkspace):
		return Mapping{}, errs.Invalid("invalid conversation", map[string]string{"conversation_id": "must be a conversation in this workspace"})
	case errors.Is(err, ErrMemberNotInWorkspace):
		return Mapping{}, errs.Invalid("invalid user", map[string]string{"user_id": "must be a member of this workspace"})
	}
	return m, err
}

// ListMappings returns the mappings of integrationID.
func (s *Service) ListMappings(ctx context.Context, p auth.Principal, integrationID uuid.UUID) ([]Mapping, error) {
	if _, err := s.authorizeIntegration(ctx, p, integrationID); err != nil {
		return nil, err
	}
	return s.repo.ListMappings(ctx, integrationID)
}

// UpdateMappingMode switches a channel mapping between mirror and trigger.
func (s *Service) UpdateMappingMode(ctx context.Context, p auth.Principal, integrationID, id uuid.UUID, mode string) (Mapping, error) {
	if _, err := s.authorizeIntegration(ctx, p, integrationID); err != nil {
		return Mapping{}, err
	}
	m, ok := parseMode(mode)
	if !ok || mode == "" {
		return Mapping{}, errs.Invalid("invalid mode", map[string]string{"mode": "must be mirror or trigger"})
	}
	out, err := s.repo.UpdateMappingMode(ctx, integrationID, id, m, p.ID)
	return out, mappingNotFound(err)
}

// DeleteMapping removes a mapping.
func (s *Service) DeleteMapping(ctx context.Context, p auth.Principal, integrationID, id uuid.UUID) error {
	if _, err := s.authorizeIntegration(ctx, p, integrationID); err != nil {
		return err
	}
	return mappingNotFound(s.repo.DeleteMapping(ctx, integrationID, id, p.ID))
}

// authorizeIntegration loads the integration and checks p may manage its
// workspace. A missing integration and a workspace p cannot see are the same
// 404.
func (s *Service) authorizeIntegration(ctx context.Context, p auth.Principal, id uuid.UUID) (Integration, error) {
	stored, err := s.repo.Get(ctx, id)
	if err != nil {
		return Integration{}, notFound(err)
	}
	if err := s.az.Can(ctx, p, authz.ActionManageIntegrations, authz.Workspace(stored.WorkspaceID)); err != nil {
		if e, ok := errs.As(err); ok && e.Kind == errs.KindNotFound {
			return Integration{}, errs.NotFound("integration not found")
		}
		return Integration{}, err
	}
	return stored.Integration, nil
}

func validateMapping(in MappingInput) (NewMapping, error) {
	fields := map[string]string{}
	n := NewMapping{ExternalID: in.ExternalID, ConversationID: in.ConversationID, UserID: in.UserID}
	if !externalIDPattern.MatchString(in.ExternalID) {
		fields["external_id"] = "must be 2 to 32 uppercase letters or digits"
	}
	mode, modeOK := parseMode(in.Mode)
	switch MappingKind(in.Kind) {
	case KindChannel:
		n.Kind = KindChannel
		if in.ConversationID == nil {
			fields["conversation_id"] = "is required for a channel mapping"
		}
		if in.UserID != nil {
			fields["user_id"] = "is not allowed on a channel mapping"
		}
		switch {
		case in.Mode == "":
			mode = ModeMirror
		case !modeOK:
			fields["mode"] = "must be mirror or trigger"
		}
		n.Mode = mode
	case KindUser:
		n.Kind = KindUser
		if in.UserID == nil {
			fields["user_id"] = "is required for a user mapping"
		}
		if in.ConversationID != nil {
			fields["conversation_id"] = "is not allowed on a user mapping"
		}
		if in.Mode != "" {
			fields["mode"] = "is not allowed on a user mapping"
		}
	default:
		fields["kind"] = "must be channel or user"
	}
	if len(fields) > 0 {
		return NewMapping{}, errs.Invalid("invalid mapping", fields)
	}
	return n, nil
}

func parseMode(s string) (Mode, bool) {
	switch Mode(s) {
	case ModeMirror, ModeTrigger:
		return Mode(s), true
	}
	return "", false
}

func mappingNotFound(err error) error {
	if errors.Is(err, ErrNotFound) {
		return errs.NotFound("mapping not found")
	}
	return err
}
