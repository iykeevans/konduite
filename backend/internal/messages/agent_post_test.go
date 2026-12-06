package messages_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

// agentParticipants marks which (workspace, conversation, agent) rows exist.
type agentParticipants map[[3]uuid.UUID]bool

func (f agentParticipants) IsParticipant(_ context.Context, ws, conv uuid.UUID, p auth.Principal) (bool, error) {
	return p.Kind == auth.KindAgent && f[[3]uuid.UUID{ws, conv, p.ID}], nil
}

// agentGrants holds the project grants an agent has: a missing key is a revoked
// or never-given grant.
type agentGrants map[[2]uuid.UUID]authz.ProjectGrant

func (f agentGrants) ProjectGrant(_ context.Context, agent, project uuid.UUID) (authz.ProjectGrant, error) {
	g, ok := f[[2]uuid.UUID{agent, project}]
	if !ok {
		return authz.ProjectGrant{}, authz.ErrNoGrant
	}
	return g, nil
}

type agentFixture struct {
	svc      *messages.Service
	repo     *fakeMessageRepo
	agent    auth.Principal // participant of open and scoped, full grant on the project
	viewOnly auth.Principal // participant of scoped, view-only grant
	revoked  auth.Principal // participant of scoped, grant revoked
	outside  auth.Principal // in no conversation
	open     uuid.UUID      // workspace-wide
	scoped   uuid.UUID      // in project
	member   auth.Principal // workspace developer, project contributor
}

func newAgentFixture(t *testing.T) agentFixture {
	t.Helper()
	ws, proj := uuid.New(), uuid.New()
	f := agentFixture{
		agent:    auth.Principal{Kind: auth.KindAgent, ID: uuid.New()},
		viewOnly: auth.Principal{Kind: auth.KindAgent, ID: uuid.New()},
		revoked:  auth.Principal{Kind: auth.KindAgent, ID: uuid.New()},
		outside:  auth.Principal{Kind: auth.KindAgent, ID: uuid.New()},
		member:   auth.Principal{Kind: auth.KindUser, ID: uuid.New()},
		open:     uuid.New(),
		scoped:   uuid.New(),
	}
	dir := fakeDirectory{
		fakeMemberships: fakeMemberships{{ws, f.member.ID}: authz.RoleDeveloper},
		projects:        map[uuid.UUID]uuid.UUID{proj: ws},
		projectRoles:    map[[2]uuid.UUID]authz.ProjectRole{{proj, f.member.ID}: authz.ProjectRoleContributor},
	}
	participants := agentParticipants{
		{ws, f.open, f.agent.ID}:      true,
		{ws, f.scoped, f.agent.ID}:    true,
		{ws, f.scoped, f.viewOnly.ID}: true,
		{ws, f.scoped, f.revoked.ID}:  true,
	}
	grants := agentGrants{
		{f.agent.ID, proj}:    {WorkspaceID: ws, Actions: []authz.Action{authz.ActionViewProject, authz.ActionContribute}},
		{f.viewOnly.ID, proj}: {WorkspaceID: ws, Actions: []authz.Action{authz.ActionViewProject}},
	}
	convs := fakeConversationRepo{rows: map[uuid.UUID]conversations.Conversation{
		f.open:   {ID: f.open, WorkspaceID: ws},
		f.scoped: {ID: f.scoped, WorkspaceID: ws, ProjectID: &proj},
	}}
	f.repo = &fakeMessageRepo{seq: map[uuid.UUID]int64{}}
	az := authz.NewWithProjects(dir,
		authz.WithGrants(auth.KindAgent, grants),
		authz.WithConversationParticipants(participants))
	f.svc = messages.NewService(f.repo, conversations.NewService(convs, az))
	return f
}

func TestAgentPostIsStoredWithTheAgentAsSender(t *testing.T) {
	f := newAgentFixture(t)
	m, created, err := f.svc.Post(t.Context(), f.agent, f.open, messages.PostInput{IdempotencyKey: "echo-1", Content: "echo: hi"})
	if err != nil || !created {
		t.Fatalf("Post = created %v, err %v", created, err)
	}
	if m.Sender.Kind != conversations.KindAgent || m.Sender.ID != f.agent.ID {
		t.Errorf("sender = %+v, want the agent", m.Sender)
	}
	if len(f.repo.postings) != 1 || f.repo.postings[0].Message.Sender.Kind != conversations.KindAgent {
		t.Errorf("postings = %+v, want one posting with an agent sender", f.repo.postings)
	}
}

func TestAgentPostAuthorization(t *testing.T) {
	f := newAgentFixture(t)
	tests := []struct {
		name         string
		p            auth.Principal
		conversation uuid.UUID
		want         errs.Kind
	}{
		{"participant agent posts to a workspace-wide conversation", f.agent, f.open, ""},
		{"participant agent with a full grant posts in the project", f.agent, f.scoped, ""},
		{"participant agent with a view-only grant cannot post", f.viewOnly, f.scoped, errs.KindForbidden},
		{"participant agent with a revoked grant cannot see it", f.revoked, f.scoped, errs.KindNotFound},
		{"agent outside a workspace-wide conversation cannot see it", f.outside, f.open, errs.KindNotFound},
		{"agent outside a project conversation cannot see it", f.outside, f.scoped, errs.KindNotFound},
		{"user with an agent's id gets nothing", auth.Principal{Kind: auth.KindUser, ID: f.agent.ID}, f.open, errs.KindNotFound},
		{"unknown conversation", f.agent, uuid.New(), errs.KindNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := f.svc.Post(t.Context(), tt.p, tt.conversation, messages.PostInput{Content: "hi"})
			if errKind(err) != tt.want || (tt.want == "" && err != nil) {
				t.Errorf("err = %v, want kind %q", err, tt.want)
			}
		})
	}
	if len(f.repo.postings) != 2 {
		t.Errorf("stored %d messages, want only the 2 allowed", len(f.repo.postings))
	}
}

func TestAgentRetryReturnsTheOriginal(t *testing.T) {
	f := newAgentFixture(t)
	first, _, err := f.svc.Post(t.Context(), f.agent, f.open, messages.PostInput{IdempotencyKey: "k", Content: "x"})
	if err != nil {
		t.Fatal(err)
	}
	again, created, err := f.svc.Post(t.Context(), f.agent, f.open, messages.PostInput{IdempotencyKey: "k", Content: "x"})
	if err != nil || created || again.ID != first.ID {
		t.Errorf("retry = %v, created %v, err %v; want the original message", again.ID, created, err)
	}
}
