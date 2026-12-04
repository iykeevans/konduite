// Package tasks creates, lists, shows and updates the tasks in a project. A
// task can be linked to a conversation in the same workspace.
package tasks

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
)

// Authorizer is the part of *authz.Authorizer the service uses.
type Authorizer interface {
	Can(ctx context.Context, p auth.Principal, action authz.Action, r authz.Resource) error
}

// Task statuses.
const (
	StatusTodo       = "todo"
	StatusInProgress = "in_progress"
	StatusDone       = "done"
	StatusCancelled  = "cancelled"
)

var statuses = []string{StatusTodo, StatusInProgress, StatusDone, StatusCancelled}

// Assignee kinds.
const (
	AssigneeUser  = "user"
	AssigneeAgent = "agent"
)

// Assignee is the user or agent a task is assigned to.
type Assignee struct {
	Type string
	ID   uuid.UUID
}

// OptionalAssignee tells an absent field from an explicit null: Set is true
// when the field was supplied and Value is nil when it was null.
type OptionalAssignee struct {
	Set   bool
	Value *Assignee
}

// Task is a unit of work in a project. ConversationID is nil when the task
// is not linked to a conversation and Assignee is nil when it is unassigned.
type Task struct {
	ID             uuid.UUID
	WorkspaceID    uuid.UUID
	ProjectID      uuid.UUID
	ConversationID *uuid.UUID
	Title          string
	Description    string
	Status         string
	Assignee       *Assignee
	CreatedBy      uuid.UUID
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// CreateInput is what a user supplies to create a task. An empty Status
// means todo.
type CreateInput struct {
	Title          string
	Description    string
	Status         string
	ConversationID *uuid.UUID
	Assignee       *Assignee
}

// OptionalUUID tells an absent field from an explicit null: Set is true when
// the field was supplied and ID is nil when it was null.
type OptionalUUID struct {
	Set bool
	ID  *uuid.UUID
}

// UpdateInput is a partial update. Nil fields are left unchanged. Supplying
// a null ConversationID unlinks the task, and a null Assignee unassigns it.
type UpdateInput struct {
	Title          *string
	Description    *string
	Status         *string
	ConversationID OptionalUUID
	Assignee       OptionalAssignee
}

// Cursor marks the last task of a page; the next page starts after it.
type Cursor struct {
	CreatedAt time.Time `json:"created_at"`
	ID        uuid.UUID `json:"id"`
}

// ListInput asks for up to Limit tasks of a project after After, optionally
// only those with Status or linked to ConversationID.
type ListInput struct {
	After          *Cursor
	Status         string
	ConversationID *uuid.UUID
	Limit          int
}

// ListPage is one page of tasks. Next is nil on the last page.
type ListPage struct {
	Items []Task
	Next  *Cursor
}

// NewTask is a task to create in ProjectID, created by CreatorID.
type NewTask struct {
	ProjectID      uuid.UUID
	CreatorID      uuid.UUID
	Title          string
	Description    string
	Status         string
	ConversationID *uuid.UUID
	Assignee       *Assignee
}

// ListFilter is the repository form of ListInput.
type ListFilter struct {
	ProjectID      uuid.UUID
	After          *Cursor
	Status         string
	ConversationID *uuid.UUID
	Limit          int
}

// Repository errors.
var (
	ErrNotFound = errors.New("tasks: not found")
	// ErrConversationInvalid means the conversation does not exist, is in
	// another workspace, or belongs to a different project.
	ErrConversationInvalid = errors.New("tasks: conversation cannot be linked")
	// ErrAssigneeInvalid means the user is not in the project's workspace
	// with access to the project, or the agent has no grant on the project.
	ErrAssigneeInvalid = errors.New("tasks: assignee cannot work on the project")
)

// Repository stores tasks. Every write records its audit log entry and its
// outbox event in the same transaction. It does no authorization: the
// service checks first.
type Repository interface {
	// Create stores the task, a task.created event and a task.created audit
	// entry atomically. It returns ErrNotFound when the project is gone and
	// ErrConversationInvalid for a conversation that cannot be linked and
	// ErrAssigneeInvalid for an assignee that cannot work on the project.
	// An assignee also records a task.assigned event.
	Create(ctx context.Context, n NewTask) (Task, error)
	// Get returns task id or ErrNotFound.
	Get(ctx context.Context, id uuid.UUID) (Task, error)
	// List returns up to f.Limit tasks ordered by creation time.
	List(ctx context.Context, f ListFilter) ([]Task, error)
	// Update applies in. When a value changed it also records a
	// task.updated event and audit entry by actorID, plus a task.assigned
	// event when it set a new assignee; when nothing changed it writes
	// nothing. It returns ErrNotFound or ErrConversationInvalid.
	Update(ctx context.Context, id, actorID uuid.UUID, in UpdateInput) (Task, error)
}
