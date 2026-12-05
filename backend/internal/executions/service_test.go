package executions

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

type fixture struct {
	workspaceID, conversationID, messageID, agentID uuid.UUID
	user                                            auth.Principal
	// access decides what the caller may do in the conversation.
	access string // "contribute", "view", "hidden"
	// participants of the conversation; the agent is one by default.
	withAgent bool
	msgType   messages.Type
	repo      *fakeRepo
	az        *fakeAuthz
	svc       *Service
}

func newFixture(t *testing.T, access string) *fixture {
	t.Helper()
	return newFixtureWith(t, access)
}

func newFixtureWith(t *testing.T, access string, opts ...Option) *fixture {
	t.Helper()
	f := &fixture{
		workspaceID:    uuid.New(),
		conversationID: uuid.New(),
		messageID:      uuid.New(),
		agentID:        uuid.New(),
		user:           auth.Principal{Kind: auth.KindUser, ID: uuid.New()},
		access:         access,
		withAgent:      true,
		msgType:        messages.TypeTask,
		repo:           newFakeRepo(),
	}
	convs := &fakeConvs{f: f}
	msgs := &fakeMsgs{f: f}
	f.az = &fakeAuthz{role: "owner"}
	f.svc = NewService(f.repo, convs, msgs, f.az, opts...)
	return f
}

func (f *fixture) start(t *testing.T) Execution {
	t.Helper()
	e, created, err := f.svc.Start(context.Background(), f.user, StartInput{MessageID: f.messageID, AgentID: f.agentID})
	if err != nil || !created {
		t.Fatalf("setup Start = created %v, err %v", created, err)
	}
	return e
}

type fakeConvs struct{ f *fixture }

func (c *fakeConvs) check(_ auth.Principal, id uuid.UUID, needContribute bool) (conversations.Conversation, error) {
	if id != c.f.conversationID || c.f.access == "hidden" {
		return conversations.Conversation{}, errs.NotFound("conversation not found")
	}
	if needContribute && c.f.access != "contribute" {
		return conversations.Conversation{}, errs.Forbidden("you do not have permission to do this")
	}
	conv := conversations.Conversation{ID: c.f.conversationID, WorkspaceID: c.f.workspaceID}
	if c.f.withAgent {
		conv.Participants = []conversations.Participant{{Kind: conversations.KindAgent, ID: c.f.agentID}}
	}
	return conv, nil
}

func (c *fakeConvs) Get(_ context.Context, p auth.Principal, id uuid.UUID) (conversations.Conversation, error) {
	return c.check(p, id, false)
}

func (c *fakeConvs) Changeable(_ context.Context, p auth.Principal, id uuid.UUID) (conversations.Conversation, error) {
	return c.check(p, id, true)
}

type fakeMsgs struct{ f *fixture }

func (m *fakeMsgs) Get(_ context.Context, id uuid.UUID) (messages.Message, error) {
	if id != m.f.messageID {
		return messages.Message{}, messages.ErrNotFound
	}
	return messages.Message{ID: id, ConversationID: m.f.conversationID, Type: m.f.msgType}, nil
}

type fakeRepo struct {
	rows        map[uuid.UUID]Execution
	history     map[uuid.UUID][]Event
	receipt     *Receipt
	provider    string
	providerErr error
	// mode is the workspace policy; empty means no row (required).
	mode Mode
	// decisions records the audit kinds written by Decide, in order.
	decisions []string
	// runtime is the agent's runtime and runtimeMode its reported mode; an
	// empty mode means the runtime reported none (required).
	runtime     uuid.UUID
	runtimeMode Mode
	// failCalls and lostCalls record the runtime-lost writes; failResult is
	// what they return, and lastReason the reason of the latest ReportStatus.
	failCalls  []failCall
	lostCalls  []time.Duration
	failResult []StatusReport
	lastReason FailureReason
}

type failCall struct {
	runtime uuid.UUID
	keep    []RunRef
}

func (r *fakeRepo) AgentRuntime(context.Context, uuid.UUID) (uuid.UUID, Mode, error) {
	if r.runtimeMode == "" {
		return r.runtime, ModeRequired, nil
	}
	return r.runtime, r.runtimeMode, nil
}

func (r *fakeRepo) AwaitingForRuntime(_ context.Context, _ uuid.UUID, limit int) ([]Execution, error) {
	var out []Execution
	for _, e := range r.rows {
		if e.Status == StatusAwaitingApproval && len(out) < limit {
			out = append(out, e)
		}
	}
	return out, nil
}

func (r *fakeRepo) Mode(context.Context, uuid.UUID) (Mode, error) {
	if r.mode == "" {
		return ModeRequired, nil
	}
	return r.mode, nil
}

func (r *fakeRepo) Decide(_ context.Context, id uuid.UUID, d Decision, _ uuid.UUID) (Execution, bool, error) {
	e, ok := r.rows[id]
	if !ok {
		return Execution{}, false, ErrNotFound
	}
	if !d.Allows(e.Status) {
		return Execution{}, false, ErrDecisionNotAllowed
	}
	if e.Status == d.To {
		return e, false, nil
	}
	from := e.Status
	e.Status = d.To
	r.rows[id] = e
	r.history[id] = append(r.history[id], Event{Seq: int32(len(r.history[id]) + 1), From: &from, To: d.To, OccurredAt: time.Now()}) //nolint:gosec // test history is tiny
	r.decisions = append(r.decisions, d.Action)
	return e, true, nil
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{rows: map[uuid.UUID]Execution{}, history: map[uuid.UUID][]Event{}, provider: "claude"}
}

func (r *fakeRepo) Start(_ context.Context, n NewExecution) (Execution, bool, error) {
	for _, e := range r.rows {
		if e.MessageID == n.MessageID && e.AgentID == n.AgentID {
			return e, false, nil
		}
	}
	e := Execution{
		ID: uuid.New(), WorkspaceID: n.WorkspaceID, ConversationID: n.ConversationID,
		MessageID: n.MessageID, AgentID: n.AgentID, CorrelationID: n.CorrelationID,
		Status: n.Status, RequestedBy: n.RequestedBy, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	r.rows[e.ID] = e
	r.history[e.ID] = []Event{{Seq: 1, To: n.Status, OccurredAt: e.CreatedAt}}
	return e, true, nil
}

func (r *fakeRepo) Get(_ context.Context, id uuid.UUID) (Execution, error) {
	e, ok := r.rows[id]
	if !ok {
		return Execution{}, ErrNotFound
	}
	return e, nil
}

func (r *fakeRepo) Transition(_ context.Context, id uuid.UUID, to Status) (Execution, Status, bool, error) {
	e, ok := r.rows[id]
	if !ok {
		return Execution{}, "", false, ErrNotFound
	}
	if e.Status == to {
		return e, to, false, nil
	}
	if err := Transition(e.Status, to); err != nil {
		return Execution{}, "", false, err
	}
	from := e.Status
	e.Status = to
	e.UpdatedAt = time.Now()
	if to.IsTerminal() {
		now := e.UpdatedAt
		e.FinishedAt = &now
	}
	r.rows[id] = e
	r.history[id] = append(r.history[id], Event{Seq: int32(len(r.history[id]) + 1), From: &from, To: to, OccurredAt: e.UpdatedAt}) //nolint:gosec // test history is tiny
	return e, from, true, nil
}

func (r *fakeRepo) AgentProvider(context.Context, uuid.UUID) (string, error) {
	return r.provider, r.providerErr
}

func (r *fakeRepo) Events(_ context.Context, id uuid.UUID, afterSeq int32, _ int) ([]Event, error) {
	var out []Event
	for _, ev := range r.history[id] {
		if ev.Seq > afterSeq {
			out = append(out, ev)
		}
	}
	return out, nil
}

func (r *fakeRepo) Receipt(context.Context, uuid.UUID, uuid.UUID) (*Receipt, error) {
	return r.receipt, nil
}

func wantKind(t *testing.T, err error, kind errs.Kind) {
	t.Helper()
	e, ok := errs.As(err)
	if !ok || e.Kind != kind {
		t.Fatalf("err = %v, want kind %s", err, kind)
	}
}

func TestStartRules(t *testing.T) {
	tests := []struct {
		name      string
		access    string
		withAgent bool
		msgType   messages.Type
		principal string // "user" or "agent"
		messageID bool   // use the real message id
		agentID   bool   // use the real agent id
		wantKind  errs.Kind
		wantField string
	}{
		{name: "contributor starts a task run", access: "contribute", withAgent: true, msgType: messages.TypeTask, principal: "user", messageID: true, agentID: true},
		{name: "viewer is refused", access: "view", withAgent: true, msgType: messages.TypeTask, principal: "user", messageID: true, agentID: true, wantKind: errs.KindForbidden},
		{name: "hidden conversation looks like a missing message", access: "hidden", withAgent: true, msgType: messages.TypeTask, principal: "user", messageID: true, agentID: true, wantKind: errs.KindNotFound},
		{name: "unknown message", access: "contribute", withAgent: true, msgType: messages.TypeTask, principal: "user", messageID: false, agentID: true, wantKind: errs.KindNotFound},
		{name: "agent principal gets 404", access: "contribute", withAgent: true, msgType: messages.TypeTask, principal: "agent", messageID: true, agentID: true, wantKind: errs.KindNotFound},
		{name: "text message is not runnable", access: "contribute", withAgent: true, msgType: messages.TypeText, principal: "user", messageID: true, agentID: true, wantKind: errs.KindInvalid, wantField: "message_id"},
		{name: "agent must be a participant", access: "contribute", withAgent: false, msgType: messages.TypeTask, principal: "user", messageID: true, agentID: true, wantKind: errs.KindInvalid, wantField: "agent_id"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, tt.access)
			f.withAgent = tt.withAgent
			f.msgType = tt.msgType
			p := f.user
			if tt.principal == "agent" {
				p = auth.Principal{Kind: auth.KindAgent, ID: uuid.New()}
			}
			in := StartInput{MessageID: uuid.New(), AgentID: uuid.New()}
			if tt.messageID {
				in.MessageID = f.messageID
			}
			if tt.agentID {
				in.AgentID = f.agentID
			}
			_, created, err := f.svc.Start(context.Background(), p, in)
			if tt.wantKind == "" {
				if err != nil || !created {
					t.Fatalf("Start = created %v, err %v; want created", created, err)
				}
				return
			}
			wantKind(t, err, tt.wantKind)
			if tt.wantField != "" {
				e, _ := errs.As(err)
				if _, ok := e.Fields[tt.wantField]; !ok {
					t.Fatalf("fields = %v, want %q", e.Fields, tt.wantField)
				}
			}
		})
	}
}

func TestStartRequiresIDs(t *testing.T) {
	f := newFixture(t, "contribute")
	_, _, err := f.svc.Start(context.Background(), f.user, StartInput{})
	wantKind(t, err, errs.KindInvalid)
}

func TestStartIsIdempotentPerMessageAndAgent(t *testing.T) {
	f := newFixture(t, "contribute")
	first := f.start(t)
	again, created, err := f.svc.Start(context.Background(), f.user, StartInput{MessageID: f.messageID, AgentID: f.agentID})
	if err != nil {
		t.Fatalf("second Start err = %v", err)
	}
	if created {
		t.Fatal("second Start created a new execution")
	}
	if again.ID != first.ID {
		t.Fatalf("second Start returned %s, want %s", again.ID, first.ID)
	}
}

func TestGetHidesExecutionsTheCallerCannotRead(t *testing.T) {
	tests := []struct {
		name   string
		access string
		kind   errs.Kind
	}{
		{"reader", "view", ""},
		{"hidden", "hidden", errs.KindNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, "contribute")
			e := f.start(t)
			f.access = tt.access
			got, _, err := f.svc.Get(context.Background(), f.user, e.ID)
			if tt.kind == "" {
				if err != nil || got.ID != e.ID {
					t.Fatalf("Get = %v, %v", got.ID, err)
				}
				return
			}
			wantKind(t, err, tt.kind)
		})
	}
}

func TestGetUnknownIsNotFound(t *testing.T) {
	f := newFixture(t, "contribute")
	_, _, err := f.svc.Get(context.Background(), f.user, uuid.New())
	wantKind(t, err, errs.KindNotFound)
}

func TestCancel(t *testing.T) {
	tests := []struct {
		name    string
		access  string
		start   Status
		want    Status
		kind    errs.Kind
		changed bool
	}{
		{name: "queued is cancelled", access: "contribute", start: StatusQueued, want: StatusCancelled, changed: true},
		{name: "running is cancelled", access: "contribute", start: StatusRunning, want: StatusCancelled, changed: true},
		{name: "awaiting approval is cancelled", access: "contribute", start: StatusAwaitingApproval, want: StatusCancelled, changed: true},
		{name: "cancelling twice is a no-op", access: "contribute", start: StatusCancelled, want: StatusCancelled},
		{name: "succeeded cannot be cancelled", access: "contribute", start: StatusSucceeded, kind: errs.KindConflict},
		{name: "failed cannot be cancelled", access: "contribute", start: StatusFailed, kind: errs.KindConflict},
		{name: "viewer is refused", access: "view", start: StatusQueued, kind: errs.KindForbidden},
		{name: "hidden looks missing", access: "hidden", start: StatusQueued, kind: errs.KindNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, "contribute")
			e := f.start(t)
			f.setStatus(e.ID, tt.start)
			f.access = tt.access
			got, err := f.svc.Cancel(context.Background(), f.user, e.ID)
			if tt.kind != "" {
				wantKind(t, err, tt.kind)
				return
			}
			if err != nil {
				t.Fatalf("Cancel err = %v", err)
			}
			if got.Status != tt.want {
				t.Fatalf("status = %s, want %s", got.Status, tt.want)
			}
			if tt.changed && len(f.repo.history[e.ID]) < 2 {
				t.Fatal("cancel wrote no history row")
			}
		})
	}
}

func TestCancelUnknownIsNotFound(t *testing.T) {
	f := newFixture(t, "contribute")
	_, err := f.svc.Cancel(context.Background(), f.user, uuid.New())
	wantKind(t, err, errs.KindNotFound)
}

func TestEventsReturnsHistoryAfterSeq(t *testing.T) {
	f := newFixture(t, "contribute")
	e := f.start(t)
	if _, _, err := f.repo.Decide(context.Background(), e.ID, ApproveDecision, f.user.ID); err != nil {
		t.Fatalf("setup approve err = %v", err)
	}
	if _, _, _, err := f.repo.Transition(context.Background(), e.ID, StatusRunning); err != nil {
		t.Fatalf("setup Transition err = %v", err)
	}
	got, err := f.svc.Events(context.Background(), f.user, e.ID, 1, 10)
	if err != nil {
		t.Fatalf("Events err = %v", err)
	}
	if len(got) != 2 || got[0].To != StatusQueued || got[1].To != StatusRunning {
		t.Fatalf("Events = %+v, want one running row", got)
	}
}

// setStatus moves the stored execution without going through the machine,
// to set up a fixture in any status.
func (f *fixture) setStatus(id uuid.UUID, s Status) {
	e := f.repo.rows[id]
	e.Status = s
	f.repo.rows[id] = e
}
