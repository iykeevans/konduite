package authz_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

// An agent may do exactly the project actions it is granted, and never the
// others, whatever the stored grant says. Both grant shapes below must give
// the same answers: the narrow one is what agent_project_access holds today,
// the broad one is a row that would have to get past the CHECK constraint.
func TestCanProjectAgentActionsAreCappedAtGrantable(t *testing.T) {
	ws, proj, agent := uuid.New(), uuid.New(), uuid.New()
	allActions := []authz.Action{
		authz.ActionViewProject, authz.ActionContribute, authz.ActionUpdateProject,
		authz.ActionDeleteProject, authz.ActionViewProjectMembers, authz.ActionManageProjectMembers,
		authz.ActionManageProjectAgents, authz.ActionViewWorkspace, authz.ActionManageAgents,
		authz.ActionCreateConversation,
	}
	grants := map[string][]authz.Action{
		"narrow": {authz.ActionViewProject, authz.ActionContribute},
		"broad":  allActions,
	}
	want := map[authz.Action]errs.Kind{
		authz.ActionViewProject:          "",
		authz.ActionContribute:           "",
		authz.ActionUpdateProject:        errs.KindForbidden,
		authz.ActionDeleteProject:        errs.KindForbidden,
		authz.ActionViewProjectMembers:   errs.KindForbidden,
		authz.ActionManageProjectMembers: errs.KindForbidden,
		authz.ActionManageProjectAgents:  errs.KindForbidden,
		authz.ActionViewWorkspace:        errs.KindForbidden,
		authz.ActionManageAgents:         errs.KindForbidden,
		authz.ActionCreateConversation:   errs.KindForbidden,
	}
	for name, actions := range grants {
		a := authz.New(fakeDirectory{}, authz.WithGrants(auth.KindAgent, fakeGrants{
			{agent, proj}: {WorkspaceID: ws, Actions: actions},
		}))
		for action, wantKind := range want {
			t.Run(name+"/"+string(action), func(t *testing.T) {
				err := a.Can(t.Context(), auth.Principal{Kind: auth.KindAgent, ID: agent}, action, authz.Project(proj))
				assertKind(t, err, wantKind)
			})
		}
	}
}

// Agent grants are keyed by kind. A user whose id happens to match a granted
// agent id must not inherit the agent's project access.
func TestCanProjectUserIDMatchingAgentGrantGetsNothing(t *testing.T) {
	ws, proj, id := uuid.New(), uuid.New(), uuid.New()
	a := authz.New(fakeDirectory{}, authz.WithGrants(auth.KindAgent, fakeGrants{
		{id, proj}: {WorkspaceID: ws, Actions: []authz.Action{authz.ActionViewProject, authz.ActionContribute}},
	}))

	err := a.Can(t.Context(), auth.Principal{Kind: auth.KindUser, ID: id}, authz.ActionViewProject, authz.Project(proj))

	assertKind(t, err, errs.KindNotFound)
}
