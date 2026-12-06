package authz

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

// ConversationParticipants reports whether p is a participant of a
// conversation in workspaceID. Only an agent in that workspace can be one.
type ConversationParticipants interface {
	IsParticipant(ctx context.Context, workspaceID, conversationID uuid.UUID, p auth.Principal) (bool, error)
}

// ErrNoConversationLookup is returned by Can for an agent on a Conversation
// resource when no ConversationParticipants was configured. It is a wiring
// bug, so it is a 500.
var ErrNoConversationLookup = errors.New("authz: no conversation participant lookup configured")

// WithConversationParticipants lets agents act on Conversation resources
// they participate in.
func WithConversationParticipants(c ConversationParticipants) Option {
	return func(a *Authorizer) { a.participants = c }
}

// canConversation checks conversation.view and conversation.contribute.
// Users get the rule of the workspace or project the conversation is in, so
// their answers match the Workspace and Project resources exactly. An agent
// needs to be a participant of the conversation, and for a project
// conversation it also needs its project grant for the matching action.
func (a *Authorizer) canConversation(ctx context.Context, p auth.Principal, action Action, r Resource) error {
	if r.WorkspaceID == uuid.Nil {
		return errors.New("authz: conversation resource has no workspace id")
	}
	if action != ActionViewConversation && action != ActionContributeConversation {
		return forbidden()
	}
	if p.Kind == auth.KindUser {
		return a.canConversationAsUser(ctx, p, action, r)
	}
	return a.canConversationByParticipation(ctx, p, action, r)
}

func (a *Authorizer) canConversationAsUser(ctx context.Context, p auth.Principal, action Action, r Resource) error {
	if r.ProjectID != uuid.Nil {
		projectAction := ActionViewProject
		if action == ActionContributeConversation {
			projectAction = ActionContribute
		}
		return a.canProject(ctx, p, projectAction, Resource{WorkspaceID: r.WorkspaceID, ProjectID: r.ProjectID})
	}
	workspaceAction := ActionViewConversations
	if action == ActionContributeConversation {
		workspaceAction = ActionCreateConversation
	}
	return a.Can(ctx, p, workspaceAction, Workspace(r.WorkspaceID))
}

func (a *Authorizer) canConversationByParticipation(ctx context.Context, p auth.Principal, action Action, r Resource) error {
	if p.Kind != auth.KindAgent {
		return conversationNotFound()
	}
	if a.participants == nil {
		return ErrNoConversationLookup
	}
	ok, err := a.participants.IsParticipant(ctx, r.WorkspaceID, r.ConversationID, p)
	if err != nil {
		return fmt.Errorf("authz: look up conversation participant: %w", err)
	}
	if !ok {
		if action == ActionViewConversation {
			return conversationNotFound()
		}
		return forbidden()
	}
	if r.ProjectID == uuid.Nil {
		return nil
	}
	projectAction := ActionViewProject
	if action == ActionContributeConversation {
		projectAction = ActionContribute
	}
	return a.canProjectByGrant(ctx, p, projectAction, Resource{WorkspaceID: r.WorkspaceID, ProjectID: r.ProjectID})
}

func conversationNotFound() error { return errs.NotFound("conversation not found") }
