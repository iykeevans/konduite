package authz_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

// fakeParticipants answers IsParticipant from a set of
// (workspace, conversation, agent) rows. Only agents can be participants
// here, as in conversation_participants for the agent type.
type fakeParticipants map[[3]uuid.UUID]bool

func (f fakeParticipants) IsParticipant(_ context.Context, ws, conv uuid.UUID, p auth.Principal) (bool, error) {
	if p.Kind != auth.KindAgent {
		return false, nil
	}
	return f[[3]uuid.UUID{ws, conv, p.ID}], nil
}

func TestCanConversationMatrix(t *testing.T) {
	ws, otherWS := uuid.New(), uuid.New()
	proj := uuid.New()
	conv := uuid.New()     // workspace-wide, in ws
	projConv := uuid.New() // in proj, in ws
	agent, outsider := uuid.New(), uuid.New()
	member, viewer := uuid.New(), uuid.New()

	dir := fakeDirectory{
		fakeMemberships: fakeMemberships{{ws, member}: authz.RoleDeveloper, {ws, viewer}: authz.RoleDeveloper},
		projects: map[uuid.UUID]fakeProject{
			proj: {workspace: ws, roles: map[uuid.UUID]authz.ProjectRole{
				member: authz.ProjectRoleContributor, viewer: authz.ProjectRoleViewer,
			}},
		},
	}
	participants := fakeParticipants{
		{ws, conv, agent}:     true,
		{ws, projConv, agent}: true,
	}
	fullGrant := []authz.Action{authz.ActionViewProject, authz.ActionContribute}
	viewGrant := []authz.Action{authz.ActionViewProject}
	grants := fakeGrants{
		{agent, proj}: {WorkspaceID: ws, Actions: fullGrant},
	}
	noGrant := fakeGrants{}
	wrongWSGrant := fakeGrants{{agent, proj}: {WorkspaceID: otherWS, Actions: fullGrant}}
	viewOnly := fakeGrants{{agent, proj}: {WorkspaceID: ws, Actions: viewGrant}}

	wsConv := authz.Conversation(conv, ws, uuid.Nil)
	projectConv := authz.Conversation(projConv, ws, proj)
	view, contribute := authz.ActionViewConversation, authz.ActionContributeConversation
	agentP := auth.Principal{Kind: auth.KindAgent, ID: agent}

	tests := []struct {
		name   string
		p      auth.Principal
		grants fakeGrants
		r      authz.Resource
		action authz.Action
		want   errs.Kind
	}{
		{"agent in workspace-wide conversation can view", agentP, grants, wsConv, view, ""},
		{"agent in workspace-wide conversation can contribute", agentP, grants, wsConv, contribute, ""},
		{"agent outside workspace-wide conversation gets 404 on view", auth.Principal{Kind: auth.KindAgent, ID: outsider}, grants, wsConv, view, errs.KindNotFound},
		{"agent outside workspace-wide conversation gets 403 on contribute", auth.Principal{Kind: auth.KindAgent, ID: outsider}, grants, wsConv, contribute, errs.KindForbidden},
		{"agent participant of another workspace's conversation is denied", agentP, grants, authz.Conversation(conv, otherWS, uuid.Nil), view, errs.KindNotFound},
		{"agent in project conversation with full grant can contribute", agentP, grants, projectConv, contribute, ""},
		{"agent in project conversation with view-only grant can view", agentP, viewOnly, projectConv, view, ""},
		{"agent in project conversation with view-only grant cannot contribute", agentP, viewOnly, projectConv, contribute, errs.KindForbidden},
		{"agent with a revoked grant gets 404 on view", agentP, noGrant, projectConv, view, errs.KindNotFound},
		{"agent with a revoked grant gets 404 on contribute", agentP, noGrant, projectConv, contribute, errs.KindNotFound},
		{"agent grant naming another workspace is 404", agentP, wrongWSGrant, projectConv, view, errs.KindNotFound},
		{"agent outside project conversation gets 404 on view", auth.Principal{Kind: auth.KindAgent, ID: outsider}, grants, projectConv, view, errs.KindNotFound},
		{"agent with a non-conversation action is 403", agentP, grants, wsConv, authz.ActionViewWorkspace, errs.KindForbidden},
		{"agent on a workspace resource is 404", agentP, grants, authz.Workspace(ws), authz.ActionViewWorkspace, errs.KindNotFound},
		{"user id equal to a participant agent id gets nothing", auth.Principal{Kind: auth.KindUser, ID: agent}, grants, wsConv, view, errs.KindNotFound},
		{"user id equal to a participant agent id gets nothing in a project", auth.Principal{Kind: auth.KindUser, ID: agent}, grants, projectConv, contribute, errs.KindNotFound},
		{"workspace member can view workspace-wide conversation", auth.Principal{Kind: auth.KindUser, ID: member}, grants, wsConv, view, ""},
		{"workspace member can contribute to workspace-wide conversation", auth.Principal{Kind: auth.KindUser, ID: member}, grants, wsConv, contribute, ""},
		{"non-member user gets 404 on workspace-wide conversation", auth.Principal{Kind: auth.KindUser, ID: outsider}, grants, wsConv, view, errs.KindNotFound},
		{"project contributor can contribute to project conversation", auth.Principal{Kind: auth.KindUser, ID: member}, grants, projectConv, contribute, ""},
		{"project viewer can view project conversation", auth.Principal{Kind: auth.KindUser, ID: viewer}, grants, projectConv, view, ""},
		{"project viewer cannot contribute to project conversation", auth.Principal{Kind: auth.KindUser, ID: viewer}, grants, projectConv, contribute, errs.KindForbidden},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := authz.New(dir,
				authz.WithGrants(auth.KindAgent, tc.grants),
				authz.WithConversationParticipants(participants))
			err := a.Can(t.Context(), tc.p, tc.action, tc.r)
			assertKind(t, err, tc.want)
		})
	}
}

// An agent on a conversation resource needs a participant lookup. Without one
// the check is a wiring bug and fails as a 500, never as an allow.
func TestCanConversationWithoutParticipantLookupFails(t *testing.T) {
	ws, conv, agent := uuid.New(), uuid.New(), uuid.New()
	a := authz.New(fakeDirectory{}, authz.WithGrants(auth.KindAgent, fakeGrants{}))

	err := a.Can(t.Context(), auth.Principal{Kind: auth.KindAgent, ID: agent}, authz.ActionViewConversation,
		authz.Conversation(conv, ws, uuid.Nil))

	if !errors.Is(err, authz.ErrNoConversationLookup) {
		t.Fatalf("err = %v, want ErrNoConversationLookup", err)
	}
	if _, ok := errs.As(err); ok {
		t.Fatalf("err = %v, want a plain error (500), not an errs kind", err)
	}
}
