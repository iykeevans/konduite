package tasks

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

const (
	maxTitleLength       = 200
	maxDescriptionLength = 5000
)

// Service is the task use cases. Every method takes the caller from the
// verified token, never from the request body.
type Service struct {
	repo Repository
	az   Authorizer
}

// NewService returns a Service storing tasks in repo and checking
// permissions with az.
func NewService(repo Repository, az Authorizer) *Service {
	return &Service{repo: repo, az: az}
}

// Create makes a task in projectID. Maintainers and contributors (and
// workspace owners and admins) may create; viewers get 403, everyone else
// 404.
func (s *Service) Create(ctx context.Context, p auth.Principal, projectID uuid.UUID, in CreateInput) (Task, error) {
	in.Title = strings.TrimSpace(in.Title)
	in.Description = strings.TrimSpace(in.Description)
	if in.Status == "" {
		in.Status = StatusTodo
	}
	fields := map[string]string{}
	checkTitle(fields, in.Title)
	checkDescription(fields, in.Description)
	checkStatus(fields, "status", in.Status)
	checkAssigneeShape(fields, in.Assignee)
	if len(fields) > 0 {
		return Task{}, errs.Invalid("invalid task", fields)
	}
	if err := s.canContribute(ctx, p, projectID); err != nil {
		return Task{}, err
	}
	task, err := s.repo.Create(ctx, NewTask{
		ProjectID: projectID, CreatorID: p.ID, Title: in.Title, Description: in.Description,
		Status: in.Status, ConversationID: in.ConversationID, Assignee: in.Assignee,
	})
	return task, domainError(err)
}

// Get returns task id if p may view its project.
func (s *Service) Get(ctx context.Context, p auth.Principal, id uuid.UUID) (Task, error) {
	task, err := s.repo.Get(ctx, id)
	if err != nil {
		return Task{}, domainError(err)
	}
	if err := s.canView(ctx, p, task.ProjectID); err != nil {
		return Task{}, asTaskNotFound(err)
	}
	return task, nil
}

// List returns a page of the tasks in projectID if p may view it.
func (s *Service) List(ctx context.Context, p auth.Principal, projectID uuid.UUID, in ListInput) (ListPage, error) {
	fields := map[string]string{}
	if in.Limit < 1 {
		fields["limit"] = "must be at least 1"
	}
	if in.Status != "" {
		checkStatus(fields, "status", in.Status)
	}
	if len(fields) > 0 {
		return ListPage{}, errs.Invalid("invalid list parameters", fields)
	}
	if err := s.canView(ctx, p, projectID); err != nil {
		return ListPage{}, err
	}
	items, err := s.repo.List(ctx, ListFilter{
		ProjectID: projectID, After: in.After, Status: in.Status,
		ConversationID: in.ConversationID, Limit: in.Limit + 1,
	})
	if err != nil {
		return ListPage{}, err
	}
	page := ListPage{Items: items}
	if len(items) > in.Limit {
		page.Items = items[:in.Limit]
		last := page.Items[in.Limit-1]
		page.Next = &Cursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	return page, nil
}

// Update changes task id. Maintainers and contributors (and workspace owners
// and admins) may update; other people who can view the project get 403,
// everyone else 404.
func (s *Service) Update(ctx context.Context, p auth.Principal, id uuid.UUID, in UpdateInput) (Task, error) {
	fields := map[string]string{}
	if in.Title != nil {
		in.Title = trimmed(*in.Title)
		checkTitle(fields, *in.Title)
	}
	if in.Description != nil {
		in.Description = trimmed(*in.Description)
		checkDescription(fields, *in.Description)
	}
	if in.Status != nil {
		checkStatus(fields, "status", *in.Status)
	}
	checkAssigneeShape(fields, in.Assignee.Value)
	if in.Title == nil && in.Description == nil && in.Status == nil && !in.ConversationID.Set && !in.Assignee.Set {
		return Task{}, errs.Invalid("provide a title, description, status, conversation_id or assignee to update", nil)
	}
	if len(fields) > 0 {
		return Task{}, errs.Invalid("invalid task", fields)
	}
	task, err := s.repo.Get(ctx, id)
	if err != nil {
		return Task{}, domainError(err)
	}
	if err := s.canContribute(ctx, p, task.ProjectID); err != nil {
		return Task{}, asTaskNotFound(err)
	}
	task, err = s.repo.Update(ctx, id, p.ID, in)
	return task, domainError(err)
}

// canView turns authz's 403 for a workspace member with no project role into
// 404: project lists hide those projects, so answering 403 would confirm
// they exist.
func (s *Service) canView(ctx context.Context, p auth.Principal, projectID uuid.UUID) error {
	err := s.az.Can(ctx, p, authz.ActionViewProject, authz.Project(projectID))
	if e, ok := errs.As(err); ok && e.Kind == errs.KindForbidden {
		return errs.NotFound("project not found")
	}
	return err
}

func (s *Service) canContribute(ctx context.Context, p auth.Principal, projectID uuid.UUID) error {
	if err := s.canView(ctx, p, projectID); err != nil {
		return err
	}
	return s.az.Can(ctx, p, authz.ActionContribute, authz.Project(projectID))
}

// asTaskNotFound gives a hidden task the same message as a missing one.
func asTaskNotFound(err error) error {
	if e, ok := errs.As(err); ok && e.Kind == errs.KindNotFound {
		return errs.NotFound("task not found")
	}
	return err
}

func trimmed(s string) *string {
	s = strings.TrimSpace(s)
	return &s
}

func checkTitle(fields map[string]string, title string) {
	switch {
	case title == "":
		fields["title"] = "required"
	case utf8.RuneCountInString(title) > maxTitleLength:
		fields["title"] = "must be at most 200 characters"
	}
}

func checkDescription(fields map[string]string, description string) {
	if utf8.RuneCountInString(description) > maxDescriptionLength {
		fields["description"] = "must be at most 5000 characters"
	}
}

func checkStatus(fields map[string]string, name, status string) {
	if !slices.Contains(statuses, status) {
		fields[name] = "must be one of todo, in_progress, done, cancelled"
	}
}

func checkAssigneeShape(fields map[string]string, a *Assignee) {
	if a == nil {
		return
	}
	if a.Type != AssigneeUser && a.Type != AssigneeAgent {
		fields["assignee"] = "type must be user or agent"
	} else if a.ID == uuid.Nil {
		fields["assignee"] = "id is required"
	}
}

func domainError(err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return errs.NotFound("task not found")
	case errors.Is(err, ErrConversationInvalid):
		return errs.Invalid("invalid task", map[string]string{
			"conversation_id": "must be a conversation in this project's workspace, not in another project",
		})
	case errors.Is(err, ErrAssigneeInvalid):
		return errs.Invalid("invalid task", map[string]string{
			"assignee": "must be a workspace member with access to this project, or an agent granted this project",
		})
	}
	return err
}
