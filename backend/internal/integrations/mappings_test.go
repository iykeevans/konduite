package integrations_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/integrations"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

func (m *fakeRepo) CreateMapping(_ context.Context, n integrations.NewMapping) (integrations.Mapping, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if n.ConversationID != nil && m.conversations[*n.ConversationID] != n.WorkspaceID {
		return integrations.Mapping{}, integrations.ErrConversationNotInWorkspace
	}
	if n.UserID != nil {
		if _, ok := m.roles[[2]uuid.UUID{n.WorkspaceID, *n.UserID}]; !ok {
			return integrations.Mapping{}, integrations.ErrMemberNotInWorkspace
		}
	}
	for _, e := range m.mappings {
		if e.IntegrationID == n.IntegrationID && e.Kind == n.Kind &&
			(e.ExternalID == n.ExternalID || ptrEq(e.ConversationID, n.ConversationID) || ptrEq(e.UserID, n.UserID)) {
			return integrations.Mapping{}, integrations.ErrMappingExists
		}
	}
	mp := integrations.Mapping{
		ID: uuid.New(), IntegrationID: n.IntegrationID, WorkspaceID: n.WorkspaceID, Kind: n.Kind, ExternalID: n.ExternalID,
		ConversationID: n.ConversationID, UserID: n.UserID, Mode: n.Mode, CreatedBy: n.CreatedBy, CreatedAt: time.Now(),
	}
	m.mappings[mp.ID] = mp
	return mp, nil
}

func ptrEq(a, b *uuid.UUID) bool { return a != nil && b != nil && *a == *b }

func (m *fakeRepo) ListMappings(_ context.Context, integrationID uuid.UUID) ([]integrations.Mapping, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []integrations.Mapping{}
	for _, e := range m.mappings {
		if e.IntegrationID == integrationID {
			out = append(out, e)
		}
	}
	return out, nil
}

func (m *fakeRepo) UpdateMappingMode(_ context.Context, integrationID, id uuid.UUID, mode integrations.Mode, _ uuid.UUID) (integrations.Mapping, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.mappings[id]
	if !ok || e.IntegrationID != integrationID || e.Kind != integrations.KindChannel {
		return integrations.Mapping{}, integrations.ErrNotFound
	}
	e.Mode = mode
	m.mappings[id] = e
	return e, nil
}

func (m *fakeRepo) DeleteMapping(_ context.Context, integrationID, id, _ uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.mappings[id]
	if !ok || e.IntegrationID != integrationID {
		return integrations.ErrNotFound
	}
	delete(m.mappings, id)
	return nil
}

type mapFixture struct {
	fixture
	repo        *fakeRepo
	integration integrations.Integration
	conv        uuid.UUID
	dev         auth.Principal
}

func newMapFixture(t *testing.T) mapFixture {
	t.Helper()
	f := newFixture(t)
	mr := f.repo
	f.svc = integrations.NewService(mr, authz.New(mr), f.slack, f.cipher)
	in := installed(t, f)
	conv := uuid.New()
	mr.conversations[conv] = f.workspace
	return mapFixture{fixture: f, repo: mr, integration: in, conv: conv, dev: f.member(authz.RoleDeveloper)}
}

func channelInput(conv uuid.UUID, mode string) integrations.MappingInput {
	return integrations.MappingInput{Kind: "channel", ExternalID: "C0123ABC", ConversationID: &conv, Mode: mode}
}

func ptr(u uuid.UUID) *uuid.UUID { return &u }

func TestCreateMappingByRole(t *testing.T) {
	tests := []struct {
		role authz.Role
		want errs.Kind
	}{
		{authz.RoleOwner, ""}, {authz.RoleAdmin, ""},
		{authz.RoleDeveloper, errs.KindForbidden}, {authz.RoleProjectManager, errs.KindForbidden},
	}
	for _, tt := range tests {
		t.Run(string(tt.role), func(t *testing.T) {
			f := newMapFixture(t)
			p := f.member(tt.role)
			_, err := f.svc.CreateMapping(t.Context(), p, f.integration.ID, channelInput(f.conv, "mirror"))
			assertKind(t, err, tt.want)
			if tt.want != "" && len(f.repo.mappings) != 0 {
				t.Error("mapping written despite denial")
			}
		})
	}
}

func TestMappingsHideIntegrationsFromNonMembers(t *testing.T) {
	f := newMapFixture(t)
	stranger := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}
	_, err := f.svc.CreateMapping(t.Context(), stranger, f.integration.ID, channelInput(f.conv, "mirror"))
	assertKind(t, err, errs.KindNotFound)
	_, err = f.svc.ListMappings(t.Context(), stranger, f.integration.ID)
	assertKind(t, err, errs.KindNotFound)
	assertKind(t, f.svc.DeleteMapping(t.Context(), stranger, f.integration.ID, uuid.New()), errs.KindNotFound)
	_, err = f.svc.UpdateMappingMode(t.Context(), stranger, f.integration.ID, uuid.New(), "trigger")
	assertKind(t, err, errs.KindNotFound)
	_, err = f.svc.CreateMapping(t.Context(), f.admin, uuid.New(), channelInput(f.conv, "mirror"))
	assertKind(t, err, errs.KindNotFound)
	if len(f.repo.mappings) != 0 {
		t.Error("mapping written for an outsider")
	}
}

func TestMappingsOfAnotherWorkspaceAreNotReachable(t *testing.T) {
	f := newMapFixture(t)
	mp, err := f.svc.CreateMapping(t.Context(), f.admin, f.integration.ID, channelInput(f.conv, "mirror"))
	if err != nil {
		t.Fatal(err)
	}
	otherAdmin := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}
	f.repo.roles[[2]uuid.UUID{uuid.New(), otherAdmin.ID}] = authz.RoleAdmin
	_, err = f.svc.ListMappings(t.Context(), otherAdmin, f.integration.ID)
	assertKind(t, err, errs.KindNotFound)
	assertKind(t, f.svc.DeleteMapping(t.Context(), otherAdmin, f.integration.ID, mp.ID), errs.KindNotFound)
}

func TestCreateMappingValidation(t *testing.T) {
	member := uuid.New()
	tests := []struct {
		name  string
		in    func(conv uuid.UUID) integrations.MappingInput
		field string
	}{
		{"unknown kind", func(c uuid.UUID) integrations.MappingInput {
			return integrations.MappingInput{Kind: "team", ExternalID: "C123", ConversationID: &c}
		}, "kind"},
		{"lowercase external id", func(c uuid.UUID) integrations.MappingInput {
			return integrations.MappingInput{Kind: "channel", ExternalID: "c123", ConversationID: &c}
		}, "external_id"},
		{"external id with symbols", func(c uuid.UUID) integrations.MappingInput {
			return integrations.MappingInput{Kind: "channel", ExternalID: "C1; DROP", ConversationID: &c}
		}, "external_id"},
		{"overlong external id", func(c uuid.UUID) integrations.MappingInput {
			return integrations.MappingInput{Kind: "channel", ExternalID: "C" + strings.Repeat("1", 40), ConversationID: &c}
		}, "external_id"},
		{"channel without conversation", func(uuid.UUID) integrations.MappingInput {
			return integrations.MappingInput{Kind: "channel", ExternalID: "C123"}
		}, "conversation_id"},
		{"channel with user", func(c uuid.UUID) integrations.MappingInput {
			return integrations.MappingInput{Kind: "channel", ExternalID: "C123", ConversationID: &c, UserID: &member}
		}, "user_id"},
		{"channel with bad mode", func(c uuid.UUID) integrations.MappingInput {
			return integrations.MappingInput{Kind: "channel", ExternalID: "C123", ConversationID: &c, Mode: "sync"}
		}, "mode"},
		{"user without member", func(uuid.UUID) integrations.MappingInput {
			return integrations.MappingInput{Kind: "user", ExternalID: "U123"}
		}, "user_id"},
		{"user with conversation", func(c uuid.UUID) integrations.MappingInput {
			return integrations.MappingInput{Kind: "user", ExternalID: "U123", UserID: &member, ConversationID: &c}
		}, "conversation_id"},
		{"user with mode", func(uuid.UUID) integrations.MappingInput {
			return integrations.MappingInput{Kind: "user", ExternalID: "U123", UserID: &member, Mode: "trigger"}
		}, "mode"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newMapFixture(t)
			_, err := f.svc.CreateMapping(t.Context(), f.admin, f.integration.ID, tt.in(f.conv))
			assertKind(t, err, errs.KindInvalid)
			if e, ok := errs.As(err); ok {
				if _, has := e.Fields[tt.field]; !has {
					t.Errorf("fields = %v, want %q", e.Fields, tt.field)
				}
			}
			if len(f.repo.mappings) != 0 {
				t.Error("invalid mapping stored")
			}
		})
	}
}

func TestCreateChannelMappingDefaultsToMirror(t *testing.T) {
	f := newMapFixture(t)
	mp, err := f.svc.CreateMapping(t.Context(), f.admin, f.integration.ID, channelInput(f.conv, ""))
	if err != nil {
		t.Fatal(err)
	}
	if mp.Mode != integrations.ModeMirror || mp.WorkspaceID != f.workspace || mp.CreatedBy != f.admin.ID {
		t.Errorf("mapping = %+v", mp)
	}
}

func TestCreateUserMappingNeedsAWorkspaceMember(t *testing.T) {
	f := newMapFixture(t)
	member := f.member(authz.RoleDeveloper)
	mp, err := f.svc.CreateMapping(t.Context(), f.admin, f.integration.ID, integrations.MappingInput{Kind: "user", ExternalID: "U0123", UserID: &member.ID})
	if err != nil {
		t.Fatal(err)
	}
	if mp.Kind != integrations.KindUser || mp.Mode != "" || *mp.UserID != member.ID {
		t.Errorf("mapping = %+v", mp)
	}
	_, err = f.svc.CreateMapping(t.Context(), f.admin, f.integration.ID, integrations.MappingInput{Kind: "user", ExternalID: "U9999", UserID: ptr(uuid.New())})
	assertKind(t, err, errs.KindInvalid)
}

func TestCreateChannelMappingNeedsAConversationInTheWorkspace(t *testing.T) {
	f := newMapFixture(t)
	_, err := f.svc.CreateMapping(t.Context(), f.admin, f.integration.ID, channelInput(uuid.New(), "mirror"))
	assertKind(t, err, errs.KindInvalid)
	foreign := uuid.New()
	f.repo.conversations[foreign] = uuid.New()
	_, err = f.svc.CreateMapping(t.Context(), f.admin, f.integration.ID, channelInput(foreign, "mirror"))
	assertKind(t, err, errs.KindInvalid)
}

func TestCreateMappingTwiceIsAConflict(t *testing.T) {
	f := newMapFixture(t)
	if _, err := f.svc.CreateMapping(t.Context(), f.admin, f.integration.ID, channelInput(f.conv, "mirror")); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.CreateMapping(t.Context(), f.admin, f.integration.ID, channelInput(f.conv, "trigger"))
	assertKind(t, err, errs.KindConflict)
}

func TestUpdateMappingMode(t *testing.T) {
	f := newMapFixture(t)
	mp, _ := f.svc.CreateMapping(t.Context(), f.admin, f.integration.ID, channelInput(f.conv, "mirror"))
	got, err := f.svc.UpdateMappingMode(t.Context(), f.admin, f.integration.ID, mp.ID, "trigger")
	if err != nil || got.Mode != integrations.ModeTrigger {
		t.Fatalf("update = %+v, %v", got, err)
	}
	_, err = f.svc.UpdateMappingMode(t.Context(), f.admin, f.integration.ID, mp.ID, "bogus")
	assertKind(t, err, errs.KindInvalid)
	_, err = f.svc.UpdateMappingMode(t.Context(), f.dev, f.integration.ID, mp.ID, "mirror")
	assertKind(t, err, errs.KindForbidden)
	_, err = f.svc.UpdateMappingMode(t.Context(), f.admin, f.integration.ID, uuid.New(), "mirror")
	assertKind(t, err, errs.KindNotFound)

	u := f.member(authz.RoleDeveloper)
	um, _ := f.svc.CreateMapping(t.Context(), f.admin, f.integration.ID, integrations.MappingInput{Kind: "user", ExternalID: "U1X", UserID: &u.ID})
	_, err = f.svc.UpdateMappingMode(t.Context(), f.admin, f.integration.ID, um.ID, "trigger")
	assertKind(t, err, errs.KindNotFound)
}

func TestListAndDeleteMappings(t *testing.T) {
	f := newMapFixture(t)
	mp, _ := f.svc.CreateMapping(t.Context(), f.admin, f.integration.ID, channelInput(f.conv, "mirror"))
	list, err := f.svc.ListMappings(t.Context(), f.admin, f.integration.ID)
	if err != nil || len(list) != 1 || list[0].ID != mp.ID {
		t.Fatalf("list = %+v, %v", list, err)
	}
	_, err = f.svc.ListMappings(t.Context(), f.dev, f.integration.ID)
	assertKind(t, err, errs.KindForbidden)
	assertKind(t, f.svc.DeleteMapping(t.Context(), f.dev, f.integration.ID, mp.ID), errs.KindForbidden)
	if err := f.svc.DeleteMapping(t.Context(), f.admin, f.integration.ID, mp.ID); err != nil {
		t.Fatal(err)
	}
	assertKind(t, f.svc.DeleteMapping(t.Context(), f.admin, f.integration.ID, mp.ID), errs.KindNotFound)
}
