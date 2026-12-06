package integrations_test

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/integrations"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

const botToken = "xoxb-super-secret-bot-token" //nolint:gosec // fake token for tests

type fakeRepo struct {
	mu            sync.Mutex
	roles         map[[2]uuid.UUID]authz.Role
	states        map[string]stateRow
	stored        map[uuid.UUID]integrations.Stored
	audits        []string
	failSaveWith  error
	conversations map[uuid.UUID]uuid.UUID
	mappings      map[uuid.UUID]integrations.Mapping
	health        map[uuid.UUID]integrations.Health
}

type stateRow struct{ workspaceID, userID uuid.UUID }

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		roles:         map[[2]uuid.UUID]authz.Role{},
		states:        map[string]stateRow{},
		stored:        map[uuid.UUID]integrations.Stored{},
		conversations: map[uuid.UUID]uuid.UUID{},
		mappings:      map[uuid.UUID]integrations.Mapping{},
		health:        map[uuid.UUID]integrations.Health{},
	}
}

func (f *fakeRepo) ListWithHealth(_ context.Context, workspaceID uuid.UUID) ([]integrations.IntegrationStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []integrations.IntegrationStatus
	for id, s := range f.stored {
		if s.WorkspaceID != workspaceID {
			continue
		}
		out = append(out, integrations.IntegrationStatus{Integration: s.Integration, Health: f.health[id]})
	}
	return out, nil
}

func (f *fakeRepo) Role(_ context.Context, workspaceID, userID uuid.UUID) (authz.Role, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	role, ok := f.roles[[2]uuid.UUID{workspaceID, userID}]
	if !ok {
		return "", authz.ErrNotMember
	}
	return role, nil
}

func (f *fakeRepo) CreateState(_ context.Context, hash []byte, workspaceID, userID uuid.UUID, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.states[string(hash)] = stateRow{workspaceID, userID}
	return nil
}

func (f *fakeRepo) ConsumeState(_ context.Context, hash []byte) (uuid.UUID, uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.states[string(hash)]
	if !ok {
		return uuid.Nil, uuid.Nil, integrations.ErrInvalidState
	}
	delete(f.states, string(hash))
	return row.workspaceID, row.userID, nil
}

func (f *fakeRepo) Save(_ context.Context, n integrations.NewIntegration) (integrations.Integration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failSaveWith != nil {
		return integrations.Integration{}, f.failSaveWith
	}
	in := integrations.Integration{
		ID: uuid.New(), WorkspaceID: n.WorkspaceID, Provider: n.Provider, ExternalID: n.ExternalID,
		ExternalName: n.ExternalName, BotUserID: n.BotUserID, Scopes: n.Scopes, InstalledBy: n.InstalledBy,
	}
	f.stored[in.ID] = integrations.Stored{Integration: in, TokenCiphertext: n.TokenCiphertext}
	f.audits = append(f.audits, "integration.connected")
	return in, nil
}

func (f *fakeRepo) Get(_ context.Context, id uuid.UUID) (integrations.Stored, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.stored[id]
	if !ok {
		return integrations.Stored{}, integrations.ErrNotFound
	}
	return s, nil
}

func (f *fakeRepo) Delete(_ context.Context, id, _ uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.stored[id]; !ok {
		return integrations.ErrNotFound
	}
	delete(f.stored, id)
	f.audits = append(f.audits, "integration.disconnected")
	return nil
}

func (f *fakeRepo) MarkDegraded(context.Context, uuid.UUID, string) error { return nil }

func (f *fakeRepo) MarkRevoked(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.stored[id]
	if !ok || s.Health == integrations.HealthRevoked {
		return nil
	}
	s.Health = integrations.HealthRevoked
	f.stored[id] = s
	f.audits = append(f.audits, "integration.revoked")
	return nil
}

type fakeSlack struct {
	mu          sync.Mutex
	install     integrations.Install
	exchangeErr error
	revokeErr   error
	codes       []string
	revoked     []string
}

func (s *fakeSlack) AuthorizeURL(state string) string {
	return "https://slack.example/oauth/v2/authorize?client_id=cid&state=" + url.QueryEscape(state)
}

func (s *fakeSlack) ExchangeCode(_ context.Context, code string) (integrations.Install, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.codes = append(s.codes, code)
	return s.install, s.exchangeErr
}

func (s *fakeSlack) Revoke(_ context.Context, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revoked = append(s.revoked, token)
	return s.revokeErr
}

type fixture struct {
	repo      *fakeRepo
	slack     *fakeSlack
	cipher    *integrations.Cipher
	svc       *integrations.Service
	workspace uuid.UUID
	admin     auth.Principal
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	repo := newFakeRepo()
	slack := &fakeSlack{install: integrations.Install{
		TeamID: "T123", TeamName: "Acme", BotUserID: "U999", Scope: "chat:write", AccessToken: botToken,
	}}
	c := testCipher(t, 3)
	f := fixture{
		repo: repo, slack: slack, cipher: c,
		svc:       integrations.NewService(repo, authz.New(repo), slack, c),
		workspace: uuid.New(),
		admin:     auth.Principal{Kind: auth.KindUser, ID: uuid.New()},
	}
	repo.roles[[2]uuid.UUID{f.workspace, f.admin.ID}] = authz.RoleAdmin
	return f
}

func (f fixture) member(role authz.Role) auth.Principal {
	p := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}
	f.repo.roles[[2]uuid.UUID{f.workspace, p.ID}] = role
	return p
}

func stateOf(t *testing.T, authorizeURL string) string {
	t.Helper()
	u, err := url.Parse(authorizeURL)
	if err != nil {
		t.Fatal(err)
	}
	s := u.Query().Get("state")
	if s == "" {
		t.Fatalf("no state in %q", authorizeURL)
	}
	return s
}

func assertKind(t *testing.T, err error, want errs.Kind) {
	t.Helper()
	var got errs.Kind
	if e, ok := errs.As(err); ok {
		got = e.Kind
	} else if err != nil {
		t.Fatalf("err = %v, want kind %q", err, want)
	}
	if got != want {
		t.Errorf("error kind = %q, want %q (err %v)", got, want, err)
	}
}

func TestConnectByRole(t *testing.T) {
	tests := []struct {
		role authz.Role
		want errs.Kind
	}{
		{authz.RoleOwner, ""}, {authz.RoleAdmin, ""},
		{authz.RoleDeveloper, errs.KindForbidden}, {authz.RoleProjectManager, errs.KindForbidden},
	}
	for _, tt := range tests {
		t.Run(string(tt.role), func(t *testing.T) {
			f := newFixture(t)
			p := f.member(tt.role)
			u, err := f.svc.Connect(t.Context(), p, f.workspace)
			assertKind(t, err, tt.want)
			if tt.want == "" && u == "" {
				t.Error("no authorize URL")
			}
		})
	}
}

func TestConnectHidesWorkspacesFromNonMembers(t *testing.T) {
	f := newFixture(t)
	stranger := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}
	_, err := f.svc.Connect(t.Context(), stranger, f.workspace)
	assertKind(t, err, errs.KindNotFound)
	_, err = f.svc.Connect(t.Context(), f.admin, uuid.New())
	assertKind(t, err, errs.KindNotFound)
}

func TestConnectStateIsUnguessableAndStoredOnlyAsAHash(t *testing.T) {
	f := newFixture(t)
	seen := map[string]bool{}
	for range 20 {
		u, err := f.svc.Connect(t.Context(), f.admin, f.workspace)
		if err != nil {
			t.Fatal(err)
		}
		s := stateOf(t, u)
		if len(s) < 43 {
			t.Errorf("state %q has fewer than 256 bits", s)
		}
		if seen[s] {
			t.Fatal("state repeated")
		}
		seen[s] = true
		if _, ok := f.repo.states[s]; ok {
			t.Error("raw state stored")
		}
	}
	if len(f.repo.states) != 20 {
		t.Errorf("stored %d states, want 20", len(f.repo.states))
	}
}

func TestCompleteInstallsWithTheWorkspaceBoundToTheState(t *testing.T) {
	f := newFixture(t)
	u, _ := f.svc.Connect(t.Context(), f.admin, f.workspace)

	got, err := f.svc.Complete(t.Context(), "the-code", stateOf(t, u))
	if err != nil {
		t.Fatal(err)
	}
	if got.WorkspaceID != f.workspace || got.InstalledBy != f.admin.ID || got.ExternalID != "T123" || got.Provider != "slack" {
		t.Errorf("integration = %+v", got)
	}
	if len(f.slack.codes) != 1 || f.slack.codes[0] != "the-code" {
		t.Errorf("codes exchanged = %v", f.slack.codes)
	}
}

func TestCompleteStoresTheTokenEncryptedAndBoundToItsRow(t *testing.T) {
	f := newFixture(t)
	u, _ := f.svc.Connect(t.Context(), f.admin, f.workspace)
	got, err := f.svc.Complete(t.Context(), "c", stateOf(t, u))
	if err != nil {
		t.Fatal(err)
	}
	ct := f.repo.stored[got.ID].TokenCiphertext
	if len(ct) == 0 || bytes.Contains(ct, []byte(botToken)) || bytes.Contains(ct, []byte("xoxb")) {
		t.Fatalf("token not encrypted at rest: %q", ct)
	}
	if _, err := f.cipher.Open(ct, nil); err == nil {
		t.Error("ciphertext opens without its context")
	}
}

func TestCompleteStateWorksOnlyOnce(t *testing.T) {
	f := newFixture(t)
	u, _ := f.svc.Connect(t.Context(), f.admin, f.workspace)
	state := stateOf(t, u)
	if _, err := f.svc.Complete(t.Context(), "c", state); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.Complete(t.Context(), "c", state)
	assertKind(t, err, errs.KindInvalid)
	if len(f.slack.codes) != 1 {
		t.Errorf("Slack called %d times, want 1", len(f.slack.codes))
	}
}

func TestCompleteRejectsUnknownAndMissingInputWithoutCallingSlack(t *testing.T) {
	f := newFixture(t)
	for name, args := range map[string][2]string{
		"unknown state": {"c", "never-issued"},
		"empty state":   {"c", ""},
		"empty code":    {"", "x"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := f.svc.Complete(t.Context(), args[0], args[1])
			assertKind(t, err, errs.KindInvalid)
		})
	}
	if len(f.slack.codes) != 0 {
		t.Error("Slack was called")
	}
}

func TestCompleteChecksTheInstallerIsStillAnAdmin(t *testing.T) {
	f := newFixture(t)
	u, _ := f.svc.Connect(t.Context(), f.admin, f.workspace)
	f.repo.roles[[2]uuid.UUID{f.workspace, f.admin.ID}] = authz.RoleDeveloper

	_, err := f.svc.Complete(t.Context(), "c", stateOf(t, u))

	if err == nil {
		t.Fatal("demoted user completed the install")
	}
	if len(f.slack.codes) != 0 || len(f.repo.stored) != 0 {
		t.Error("install proceeded after the role check failed")
	}
}

func TestCompleteReportsATeamInstalledElsewhereAsConflict(t *testing.T) {
	f := newFixture(t)
	f.repo.failSaveWith = integrations.ErrTeamTaken
	u, _ := f.svc.Connect(t.Context(), f.admin, f.workspace)
	_, err := f.svc.Complete(t.Context(), "c", stateOf(t, u))
	assertKind(t, err, errs.KindConflict)
}

func TestCompleteFailsWhenSlackRefusesTheCodeAndLeaksNothing(t *testing.T) {
	f := newFixture(t)
	f.slack.exchangeErr = errors.New("slack said: bad_code " + botToken)
	u, _ := f.svc.Connect(t.Context(), f.admin, f.workspace)
	_, err := f.svc.Complete(t.Context(), "c", stateOf(t, u))
	if err == nil {
		t.Fatal("want an error")
	}
	if len(f.repo.stored) != 0 {
		t.Error("an integration was stored")
	}
}

func installed(t *testing.T, f fixture) integrations.Integration {
	t.Helper()
	u, _ := f.svc.Connect(t.Context(), f.admin, f.workspace)
	in, err := f.svc.Complete(t.Context(), "c", stateOf(t, u))
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func TestDisconnectRevokesTheTokenAtSlackThenDeletes(t *testing.T) {
	f := newFixture(t)
	in := installed(t, f)

	if err := f.svc.Disconnect(t.Context(), f.admin, in.ID); err != nil {
		t.Fatal(err)
	}
	if len(f.slack.revoked) != 1 || f.slack.revoked[0] != botToken {
		t.Errorf("revoked = %v, want the decrypted bot token", f.slack.revoked)
	}
	if _, ok := f.repo.stored[in.ID]; ok {
		t.Error("integration still stored")
	}
}

func TestDisconnectStillDeletesWhenSlackRevokeFails(t *testing.T) {
	f := newFixture(t)
	in := installed(t, f)
	f.slack.revokeErr = errors.New("slack down")

	if err := f.svc.Disconnect(t.Context(), f.admin, in.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.repo.stored[in.ID]; ok {
		t.Error("integration still stored")
	}
}

func TestDisconnectAuthorization(t *testing.T) {
	f := newFixture(t)
	in := installed(t, f)

	dev := f.member(authz.RoleDeveloper)
	assertKind(t, f.svc.Disconnect(t.Context(), dev, in.ID), errs.KindForbidden)

	stranger := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}
	err := f.svc.Disconnect(t.Context(), stranger, in.ID)
	assertKind(t, err, errs.KindNotFound)
	if e, _ := errs.As(err); e == nil || !strings.Contains(e.Message, "integration") {
		t.Errorf("non-member message %v does not say integration not found", err)
	}
	assertKind(t, f.svc.Disconnect(t.Context(), f.admin, uuid.New()), errs.KindNotFound)

	if len(f.slack.revoked) != 0 {
		t.Error("token revoked despite failed authorization")
	}
	if _, ok := f.repo.stored[in.ID]; !ok {
		t.Error("integration deleted despite failed authorization")
	}
}
