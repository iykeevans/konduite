package integrations

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

const stateTTL = 10 * time.Minute

// Service is the integration use cases.
type Service struct {
	repo   Repository
	az     Authorizer
	slack  Slack
	cipher *Cipher
}

// NewService returns a Service. Tokens are encrypted with cipher before they
// reach repo.
func NewService(repo Repository, az Authorizer, slack Slack, cipher *Cipher) *Service {
	return &Service{repo: repo, az: az, slack: slack, cipher: cipher}
}

// Connect starts a Slack install in workspaceID and returns the URL to send
// the browser to. The state in that URL is random, stored only as a hash,
// bound to p and the workspace, and good for one callback.
func (s *Service) Connect(ctx context.Context, p auth.Principal, workspaceID uuid.UUID) (string, error) {
	if err := s.az.Can(ctx, p, authz.ActionManageIntegrations, authz.Workspace(workspaceID)); err != nil {
		return "", err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	state := base64.RawURLEncoding.EncodeToString(raw)
	if err := s.repo.CreateState(ctx, hashState(state), workspaceID, p.ID, time.Now().Add(stateTTL)); err != nil {
		return "", err
	}
	return s.slack.AuthorizeURL(state), nil
}

// Complete finishes the install Slack redirected the browser back for. The
// callback carries no session, so the workspace and user come only from the
// stored state, never from the request, and the user must still be allowed
// to manage integrations.
func (s *Service) Complete(ctx context.Context, code, state string) (Integration, error) {
	if code == "" || state == "" {
		return Integration{}, errInvalidState()
	}
	workspaceID, userID, err := s.repo.ConsumeState(ctx, hashState(state))
	if errors.Is(err, ErrInvalidState) {
		return Integration{}, errInvalidState()
	}
	if err != nil {
		return Integration{}, err
	}
	installer := auth.Principal{Kind: auth.KindUser, ID: userID}
	if err := s.az.Can(ctx, installer, authz.ActionManageIntegrations, authz.Workspace(workspaceID)); err != nil {
		return Integration{}, err
	}
	inst, err := s.slack.ExchangeCode(ctx, code)
	if err != nil {
		slog.WarnContext(ctx, "slack code exchange failed")
		return Integration{}, errs.Invalid("slack did not accept the authorization", map[string]string{"code": "was rejected by Slack"})
	}
	if inst.TeamID == "" || inst.AccessToken == "" {
		return Integration{}, errs.Invalid("slack returned an incomplete installation", nil)
	}
	sealed, err := s.cipher.Seal([]byte(inst.AccessToken), tokenContext(workspaceID, inst.TeamID))
	if err != nil {
		return Integration{}, err
	}
	in, err := s.repo.Save(ctx, NewIntegration{
		WorkspaceID: workspaceID, Provider: ProviderSlack, ExternalID: inst.TeamID, ExternalName: inst.TeamName,
		BotUserID: inst.BotUserID, Scopes: inst.Scope, TokenCiphertext: sealed, InstalledBy: userID,
	})
	if errors.Is(err, ErrTeamTaken) {
		return Integration{}, errs.Conflict("this Slack workspace is already connected to another Konduite workspace")
	}
	return in, err
}

// Cancel spends state without installing anything, for when the user
// declined on Slack. An unknown state is not an error.
func (s *Service) Cancel(ctx context.Context, state string) error {
	if state == "" {
		return nil
	}
	_, _, err := s.repo.ConsumeState(ctx, hashState(state))
	if errors.Is(err, ErrInvalidState) {
		return nil
	}
	return err
}

// Disconnect uninstalls integration id: it revokes the bot token at Slack
// and deletes the row. A failed revoke is logged and does not stop the
// delete, so an admin can always remove an integration whose Slack side is
// already gone.
func (s *Service) Disconnect(ctx context.Context, p auth.Principal, id uuid.UUID) error {
	stored, err := s.repo.Get(ctx, id)
	if err != nil {
		return notFound(err)
	}
	if err := s.az.Can(ctx, p, authz.ActionManageIntegrations, authz.Workspace(stored.WorkspaceID)); err != nil {
		if e, ok := errs.As(err); ok && e.Kind == errs.KindNotFound {
			return errs.NotFound("integration not found")
		}
		return err
	}
	token, err := s.cipher.Open(stored.TokenCiphertext, tokenContext(stored.WorkspaceID, stored.ExternalID))
	if err != nil {
		slog.WarnContext(ctx, "stored integration token cannot be decrypted; deleting without revoking", "integration_id", id)
	} else if err := s.slack.Revoke(ctx, string(token)); err != nil {
		slog.WarnContext(ctx, "slack token revoke failed; deleting anyway", "integration_id", id)
	}
	return notFound(s.repo.Delete(ctx, id, p.ID))
}

// ListHealth returns the workspace's integrations with their recorded
// health. Only owners and admins see it, and a workspace the caller is not
// in gets the same error as any other denied read.
func (s *Service) ListHealth(ctx context.Context, p auth.Principal, workspaceID uuid.UUID) ([]IntegrationStatus, error) {
	if err := s.az.Can(ctx, p, authz.ActionManageIntegrations, authz.Workspace(workspaceID)); err != nil {
		return nil, err
	}
	return s.repo.ListWithHealth(ctx, workspaceID)
}

func notFound(err error) error {
	if errors.Is(err, ErrNotFound) {
		return errs.NotFound("integration not found")
	}
	return err
}

func errInvalidState() error {
	return errs.Invalid("invalid or expired install request", map[string]string{"state": "is unknown, already used or expired"})
}

func hashState(state string) []byte {
	h := sha256.Sum256([]byte(state))
	return h[:]
}

// tokenContext ties a sealed token to its workspace and Slack team, so a
// ciphertext copied to another row does not decrypt.
func tokenContext(workspaceID uuid.UUID, teamID string) []byte {
	return []byte(ProviderSlack + ":" + workspaceID.String() + ":" + teamID)
}
