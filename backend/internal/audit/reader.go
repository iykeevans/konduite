package audit

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/httpx"
	"github.com/iykeevans/konduite/backend/internal/store"
)

// Log is one stored audit row.
type Log struct {
	ID           uuid.UUID
	ActorType    string
	ActorID      *uuid.UUID
	Action       string
	ResourceType string
	ResourceID   *uuid.UUID
	Metadata     json.RawMessage
	CreatedAt    time.Time
}

// Position is a keyset page boundary: the last row of the previous page.
type Position struct {
	CreatedAt time.Time `json:"created_at"`
	ID        uuid.UUID `json:"id"`
}

// Filter narrows a workspace's audit log. Nil fields match everything.
type Filter struct {
	WorkspaceID  uuid.UUID
	Action       *string
	ActorID      *uuid.UUID
	ResourceType *string
	ResourceID   *uuid.UUID
	After        *Position
	Limit        int
}

// Page is one page of logs, newest first.
type Page struct {
	Items []Log
	Next  *Position
}

// Repository reads audit rows.
type Repository interface {
	List(ctx context.Context, f Filter) ([]Log, error)
	// ListPlatform reads rows with no workspace; f.WorkspaceID is ignored.
	ListPlatform(ctx context.Context, f Filter) ([]Log, error)
}

// PlatformGate decides who is a platform admin. admin.Allowlist satisfies it.
type PlatformGate interface {
	Check(p auth.Principal) error
}

// Authorizer is satisfied by *authz.Authorizer.
type Authorizer interface {
	Can(ctx context.Context, p auth.Principal, action authz.Action, r authz.Resource) error
}

type postgresRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresRepository returns a Repository backed by Postgres.
func NewPostgresRepository(pool *pgxpool.Pool) Repository {
	return postgresRepository{pool: pool}
}

func (r postgresRepository) List(ctx context.Context, f Filter) ([]Log, error) {
	params := store.ListAuditLogsParams{
		WorkspaceID: &f.WorkspaceID, Action: f.Action, ActorID: f.ActorID,
		ResourceType: f.ResourceType, ResourceID: f.ResourceID,
		RowLimit: int32(f.Limit), //nolint:gosec // Limit is at most 101, set by the service.
	}
	if f.After != nil {
		params.AfterCreatedAt, params.AfterID = &f.After.CreatedAt, &f.After.ID
	}
	rows, err := store.New(r.pool).ListAuditLogs(ctx, params)
	if err != nil {
		return nil, err
	}
	out := make([]Log, len(rows))
	for i, row := range rows {
		out[i] = logFrom(row.ID, row.ActorType, row.ActorID, row.Action, row.ResourceType, row.ResourceID, row.Metadata, row.CreatedAt)
	}
	return out, nil
}

func (r postgresRepository) ListPlatform(ctx context.Context, f Filter) ([]Log, error) {
	params := store.ListPlatformAuditLogsParams{
		Action: f.Action, ActorID: f.ActorID,
		ResourceType: f.ResourceType, ResourceID: f.ResourceID,
		RowLimit: int32(f.Limit), //nolint:gosec // Limit is at most 101, set by the service.
	}
	if f.After != nil {
		params.AfterCreatedAt, params.AfterID = &f.After.CreatedAt, &f.After.ID
	}
	rows, err := store.New(r.pool).ListPlatformAuditLogs(ctx, params)
	if err != nil {
		return nil, err
	}
	out := make([]Log, len(rows))
	for i, row := range rows {
		out[i] = logFrom(row.ID, row.ActorType, row.ActorID, row.Action, row.ResourceType, row.ResourceID, row.Metadata, row.CreatedAt)
	}
	return out, nil
}

func logFrom(id uuid.UUID, actorType string, actorID *uuid.UUID, action, resourceType string, resourceID *uuid.UUID, metadata []byte, at time.Time) Log {
	return Log{
		ID: id, ActorType: actorType, ActorID: actorID, Action: action,
		ResourceType: resourceType, ResourceID: resourceID, Metadata: metadata, CreatedAt: at,
	}
}

// Service reads a workspace's audit log for owners and admins.
type Service struct {
	repo Repository
	az   Authorizer
	gate PlatformGate
}

// WithPlatformGate enables the platform-scope read. Without a gate nobody
// passes.
func (s *Service) WithPlatformGate(g PlatformGate) *Service {
	s.gate = g
	return s
}

// ListPlatform returns a page of platform-scope rows for a platform admin.
func (s *Service) ListPlatform(ctx context.Context, p auth.Principal, f Filter) (Page, error) {
	if s.gate == nil {
		return Page{}, errs.NotFound("not found")
	}
	if err := s.gate.Check(p); err != nil {
		return Page{}, err
	}
	return s.page(ctx, f, s.repo.ListPlatform)
}

func (s *Service) page(ctx context.Context, f Filter, list func(context.Context, Filter) ([]Log, error)) (Page, error) {
	size := f.Limit
	f.Limit = size + 1
	items, err := list(ctx, f)
	if err != nil {
		return Page{}, err
	}
	if len(items) <= size {
		return Page{Items: items}, nil
	}
	items = items[:size]
	last := items[size-1]
	return Page{Items: items, Next: &Position{CreatedAt: last.CreatedAt, ID: last.ID}}, nil
}

// NewService returns a Service reading from repo and checking permissions with az.
func NewService(repo Repository, az Authorizer) *Service {
	return &Service{repo: repo, az: az}
}

// List returns a page of workspace f.WorkspaceID's audit log. f.Limit is the page size.
func (s *Service) List(ctx context.Context, p auth.Principal, f Filter) (Page, error) {
	if err := s.az.Can(ctx, p, authz.ActionViewAuditLog, authz.Workspace(f.WorkspaceID)); err != nil {
		return Page{}, err
	}
	return s.page(ctx, f, s.repo.List)
}

// Handler serves GET /api/v1/workspaces/{workspaceID}/audit-logs.
type Handler struct {
	svc *Service
}

// NewHandler returns a Handler backed by svc.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// Routes mounts the audit log route behind the Supabase auth middleware.
func (h *Handler) Routes(r chi.Router) {
	r.Get("/workspaces/{workspaceID}/audit-logs", h.list)
	r.Get("/admin/audit-logs", h.listPlatform)
}

type logResponse struct {
	ID           uuid.UUID       `json:"id"`
	ActorType    string          `json:"actor_type"`
	ActorID      *uuid.UUID      `json:"actor_id"`
	Action       string          `json:"action"`
	ResourceType string          `json:"resource_type"`
	ResourceID   *uuid.UUID      `json:"resource_id"`
	Metadata     json.RawMessage `json:"metadata"`
	CreatedAt    time.Time       `json:"created_at"`
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		httpx.Error(w, r, errs.Unauthenticated("missing or invalid access token"))
		return
	}
	ws, err := uuid.Parse(chi.URLParam(r, "workspaceID"))
	if err != nil {
		httpx.Error(w, r, errs.NotFound("workspace not found"))
		return
	}
	f, ok := readFilter(w, r)
	if !ok {
		return
	}
	f.WorkspaceID = ws
	res, err := h.svc.List(r.Context(), p, f)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	writePage(w, res)
}

func (h *Handler) listPlatform(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		httpx.Error(w, r, errs.Unauthenticated("missing or invalid access token"))
		return
	}
	f, ok := readFilter(w, r)
	if !ok {
		return
	}
	res, err := h.svc.ListPlatform(r.Context(), p, f)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	writePage(w, res)
}

func readFilter(w http.ResponseWriter, r *http.Request) (Filter, bool) {
	page, err := httpx.ParsePage(r)
	if err != nil {
		httpx.Error(w, r, err)
		return Filter{}, false
	}
	f := Filter{Limit: page.Limit}
	if err := page.DecodeCursor(&f.After); err != nil {
		httpx.Error(w, r, errs.Invalid("invalid pagination parameters", map[string]string{"cursor": "is not a valid cursor"}))
		return Filter{}, false
	}
	if err := readFilters(r, &f); err != nil {
		httpx.Error(w, r, err)
		return Filter{}, false
	}
	return f, true
}

func writePage(w http.ResponseWriter, res Page) {
	items := make([]logResponse, len(res.Items))
	for i, l := range res.Items {
		items[i] = logResponse(l)
	}
	var next string
	if res.Next != nil {
		next = httpx.EncodeCursor(res.Next)
	}
	httpx.JSONPage(w, items, next)
}

func readFilters(r *http.Request, f *Filter) error {
	q := r.URL.Query()
	fields := map[string]string{}
	if v := q.Get("action"); v != "" {
		f.Action = &v
	}
	if v := q.Get("resource_type"); v != "" {
		f.ResourceType = &v
	}
	parse := func(name string) *uuid.UUID {
		v := q.Get(name)
		if v == "" {
			return nil
		}
		id, err := uuid.Parse(v)
		if err != nil {
			fields[name] = "must be a UUID"
			return nil
		}
		return &id
	}
	f.ActorID = parse("actor_id")
	f.ResourceID = parse("resource_id")
	if len(fields) > 0 {
		return errs.Invalid("invalid audit log query", fields)
	}
	return nil
}
