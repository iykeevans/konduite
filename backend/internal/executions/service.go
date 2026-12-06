package executions

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

// StartInput asks for agent AgentID to run on task message MessageID.
type StartInput struct {
	MessageID uuid.UUID
	AgentID   uuid.UUID
}

// Service starts, reads and cancels executions. Authorization is the
// conversation's: a user may start or cancel where they may contribute, and
// read where they may read.
type Service struct {
	repo    Repository
	convs   Conversations
	msgs    Messages
	az      Authorizer
	metrics *metrics
}

// NewService returns a Service storing executions in repo. az decides the
// approvals.
func NewService(repo Repository, convs Conversations, msgs Messages, az Authorizer, opts ...Option) *Service {
	o := newOptions(opts...)
	return &Service{repo: repo, convs: convs, msgs: msgs, az: az, metrics: newMetrics(o.meterProvider)}
}

// Start queues an execution of the agent on the message. created is false
// and the stored execution is returned when that agent already has one for
// the message. The message must be a task, and the agent a participant of its
// conversation. Only users start executions; other principals get 404.
func (s *Service) Start(ctx context.Context, p auth.Principal, in StartInput) (Execution, bool, error) {
	fields := map[string]string{}
	if in.MessageID == uuid.Nil {
		fields["message_id"] = "required"
	}
	if in.AgentID == uuid.Nil {
		fields["agent_id"] = "required"
	}
	if len(fields) > 0 {
		return Execution{}, false, errs.Invalid("invalid execution", fields)
	}
	if p.Kind != auth.KindUser {
		return Execution{}, false, errMessageNotFound()
	}
	msg, err := s.msgs.Get(ctx, in.MessageID)
	if errors.Is(err, messages.ErrNotFound) {
		return Execution{}, false, errMessageNotFound()
	}
	if err != nil {
		return Execution{}, false, err
	}
	conv, err := s.convs.Changeable(ctx, p, msg.ConversationID)
	if err != nil {
		if isNotFound(err) {
			return Execution{}, false, errMessageNotFound()
		}
		return Execution{}, false, err
	}
	if msg.Type != messages.TypeTask {
		return Execution{}, false, errs.Invalid("invalid execution", map[string]string{"message_id": "must be a task message"})
	}
	if !isParticipant(conv, in.AgentID) {
		return Execution{}, false, errs.Invalid("invalid execution", map[string]string{"agent_id": "must be a participant of the conversation"})
	}
	workspaceMode, err := s.repo.Mode(ctx, conv.WorkspaceID)
	if err != nil {
		return Execution{}, false, err
	}
	_, runtimeMode, err := s.repo.AgentRuntime(ctx, in.AgentID)
	if err != nil {
		return Execution{}, false, err
	}
	e, created, err := s.repo.Start(ctx, NewExecution{
		WorkspaceID:    conv.WorkspaceID,
		ProjectID:      conv.ProjectID,
		ConversationID: conv.ID,
		MessageID:      msg.ID,
		AgentID:        in.AgentID,
		CorrelationID:  uuid.New(),
		Status:         InitialStatus(Effective(workspaceMode, runtimeMode)),
		RequestedBy:    p.ID,
	})
	if err == nil && created {
		s.observeStarted(ctx, e)
	}
	return e, created, err
}

// Approve releases a run waiting for approval to the runtime. Only a
// workspace owner or admin may approve.
func (s *Service) Approve(ctx context.Context, p auth.Principal, id uuid.UUID) (Execution, error) {
	return s.decide(ctx, p, id, ApproveDecision)
}

// Deny cancels a run waiting for approval. Only a workspace owner or admin may
// deny.
func (s *Service) Deny(ctx context.Context, p auth.Principal, id uuid.UUID) (Execution, error) {
	return s.decide(ctx, p, id, DenyDecision)
}

// RuntimeCaller is a runtime that presented its access token. OwnerID is the
// user who registered it. Runtime routes act as that user, so authz.Can
// still decides each approval from the owner's role at the time of the call.
type RuntimeCaller struct {
	RuntimeID   uuid.UUID
	WorkspaceID uuid.UUID
	OwnerID     uuid.UUID
}

// RuntimeAwaiting lists the runs waiting for approval on the runtime's agents.
// The access token is the authorization, so no authz.Can call is made.
func (s *Service) RuntimeAwaiting(ctx context.Context, rt RuntimeCaller, limit int) ([]Execution, error) {
	return s.repo.AwaitingForRuntime(ctx, rt.RuntimeID, limit)
}

// RuntimeApprove releases a run the runtime holds. A run on another runtime's
// agent gets the same 404 as a missing one.
func (s *Service) RuntimeApprove(ctx context.Context, rt RuntimeCaller, id uuid.UUID) (Execution, error) {
	return s.runtimeDecide(ctx, rt, id, ApproveDecision)
}

// RuntimeDeny cancels a run the runtime holds. See RuntimeApprove.
func (s *Service) RuntimeDeny(ctx context.Context, rt RuntimeCaller, id uuid.UUID) (Execution, error) {
	return s.runtimeDecide(ctx, rt, id, DenyDecision)
}

func (s *Service) runtimeDecide(ctx context.Context, rt RuntimeCaller, id uuid.UUID, d Decision) (Execution, error) {
	e, err := s.repo.Get(ctx, id)
	if err != nil {
		return Execution{}, asExecutionNotFound(err)
	}
	runtimeID, _, err := s.repo.AgentRuntime(ctx, e.AgentID)
	if err != nil {
		return Execution{}, asExecutionNotFound(err)
	}
	if runtimeID != rt.RuntimeID {
		return Execution{}, errs.NotFound("execution not found")
	}
	return s.decide(ctx, auth.Principal{Kind: auth.KindUser, ID: rt.OwnerID}, id, d)
}

func (s *Service) decide(ctx context.Context, p auth.Principal, id uuid.UUID, d Decision) (Execution, error) {
	e, err := s.readable(ctx, p, id)
	if err != nil {
		return Execution{}, err
	}
	if err := s.az.Can(ctx, p, authz.ActionApproveExecution, authz.Workspace(e.WorkspaceID)); err != nil {
		if isNotFound(err) {
			return Execution{}, errs.NotFound("execution not found")
		}
		return Execution{}, err
	}
	updated, changed, err := s.repo.Decide(ctx, id, d, p.ID)
	if errors.Is(err, ErrDecisionNotAllowed) {
		return Execution{}, errs.Conflict("execution is not awaiting approval")
	}
	if err != nil {
		return Execution{}, asExecutionNotFound(err)
	}
	if changed {
		s.observeTransition(ctx, updated, StatusAwaitingApproval)
	}
	return updated, nil
}

// Get returns the execution and its receipt state if p may read its
// conversation. A hidden execution gets the same 404 as a missing one.
func (s *Service) Get(ctx context.Context, p auth.Principal, id uuid.UUID) (Execution, *Receipt, error) {
	e, err := s.readable(ctx, p, id)
	if err != nil {
		return Execution{}, nil, err
	}
	receipt, err := s.repo.Receipt(ctx, e.MessageID, e.AgentID)
	if err != nil {
		return Execution{}, nil, err
	}
	return e, receipt, nil
}

// List returns a page of the workspace's executions, newest first. A caller
// who is not a workspace member gets 404, and project runs the caller may not
// view are left out by the query.
func (s *Service) List(ctx context.Context, p auth.Principal, in ListInput) (Page, error) {
	if err := s.az.Can(ctx, p, authz.ActionViewConversations, authz.Workspace(in.WorkspaceID)); err != nil {
		return Page{}, err
	}
	if in.ProjectID != nil {
		if err := s.az.Can(ctx, p, authz.ActionViewProject, authz.Resource{WorkspaceID: in.WorkspaceID, ProjectID: *in.ProjectID}); err != nil {
			return Page{}, err
		}
	}
	items, err := s.repo.List(ctx, ListFilter{
		WorkspaceID: in.WorkspaceID, ProjectID: in.ProjectID, AgentID: in.AgentID, Status: in.Status,
		ViewerID: p.ID, After: in.After, Limit: in.Limit + 1,
	})
	if err != nil {
		return Page{}, err
	}
	if len(items) <= in.Limit {
		return Page{Items: items}, nil
	}
	items = items[:in.Limit]
	last := items[len(items)-1]
	return Page{Items: items, Next: &Position{CreatedAt: last.CreatedAt, ID: last.ID}}, nil
}

// Events returns a page of the execution's status history if p may read its
// conversation.
func (s *Service) Events(ctx context.Context, p auth.Principal, id uuid.UUID, afterSeq int32, limit int) ([]Event, error) {
	if _, err := s.readable(ctx, p, id); err != nil {
		return nil, err
	}
	return s.repo.Events(ctx, id, afterSeq, limit)
}

// Cancel ends an execution that has not finished. Cancelling one that is
// already cancelled returns it unchanged; one that succeeded or failed gets
// 409.
func (s *Service) Cancel(ctx context.Context, p auth.Principal, id uuid.UUID) (Execution, error) {
	e, err := s.repo.Get(ctx, id)
	if err != nil {
		return Execution{}, asExecutionNotFound(err)
	}
	if _, err := s.convs.Changeable(ctx, p, e.ConversationID); err != nil {
		return Execution{}, asExecutionNotFound(err)
	}
	if e.Status == StatusCancelled {
		return e, nil
	}
	if !Cancelable(e.Status) {
		return Execution{}, errs.Conflict("execution has already finished")
	}
	updated, from, changed, err := s.repo.Transition(ctx, id, StatusCancelled)
	if errors.Is(err, ErrInvalidTransition) {
		return Execution{}, errs.Conflict("execution has already finished")
	}
	if err != nil {
		return Execution{}, asExecutionNotFound(err)
	}
	if changed {
		s.observeTransition(ctx, updated, from)
	}
	return updated, nil
}

func (s *Service) readable(ctx context.Context, p auth.Principal, id uuid.UUID) (Execution, error) {
	e, err := s.repo.Get(ctx, id)
	if err != nil {
		return Execution{}, asExecutionNotFound(err)
	}
	if _, err := s.convs.Get(ctx, p, e.ConversationID); err != nil {
		return Execution{}, asExecutionNotFound(err)
	}
	return e, nil
}

func isParticipant(c conversations.Conversation, agentID uuid.UUID) bool {
	for _, part := range c.Participants {
		if part.Kind == conversations.KindAgent && part.ID == agentID {
			return true
		}
	}
	return false
}

// isNotFound reports whether err hides the resource: the conversation layer
// answers 403 for a readable conversation the caller may not change, and 404
// for one they cannot see.
func isNotFound(err error) bool {
	e, ok := errs.As(err)
	return ok && e.Kind == errs.KindNotFound
}

func errMessageNotFound() error {
	return errs.NotFound("message not found")
}

func asExecutionNotFound(err error) error {
	if errors.Is(err, ErrNotFound) || isNotFound(err) {
		return errs.NotFound("execution not found")
	}
	return err
}
