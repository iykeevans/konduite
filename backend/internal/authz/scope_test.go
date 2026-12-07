package authz_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

func TestCanKeepsAScopedPrincipalInItsWorkspace(t *testing.T) {
	home, other, uid := uuid.New(), uuid.New(), uuid.New()
	homeProject, otherProject := uuid.New(), uuid.New()
	a := authz.NewWithProjects(fakeDirectory{
		fakeMemberships: fakeMemberships{{home, uid}: authz.RoleOwner, {other, uid}: authz.RoleOwner},
		projects: map[uuid.UUID]fakeProject{
			homeProject:  {workspace: home},
			otherProject: {workspace: other},
		},
	})
	scoped := auth.Principal{Kind: auth.KindUser, ID: uid, WorkspaceScope: home}

	tests := []struct {
		name      string
		principal auth.Principal
		action    authz.Action
		resource  authz.Resource
		want      errs.Kind
	}{
		{"own workspace", scoped, authz.ActionViewWorkspace, authz.Workspace(home), ""},
		{"another workspace", scoped, authz.ActionViewWorkspace, authz.Workspace(other), errs.KindNotFound},
		{"own project", scoped, authz.ActionViewProject, authz.Project(homeProject), ""},
		{"project of another workspace, named by id only", scoped, authz.ActionViewProject, authz.Project(otherProject), errs.KindNotFound},
		{"own conversation", scoped, authz.ActionViewConversation, authz.Conversation(uuid.New(), home, uuid.Nil), ""},
		{"conversation of another workspace", scoped, authz.ActionViewConversation, authz.Conversation(uuid.New(), other, uuid.Nil), errs.KindNotFound},
		{"project conversation of another workspace", scoped, authz.ActionContributeConversation, authz.Conversation(uuid.New(), other, otherProject), errs.KindNotFound},
		{"unscoped user reaches both", user(uid), authz.ActionViewProject, authz.Project(otherProject), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertKind(t, a.Can(t.Context(), tt.principal, tt.action, tt.resource), tt.want)
		})
	}
}
