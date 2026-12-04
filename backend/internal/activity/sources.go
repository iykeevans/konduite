package activity

import "github.com/jackc/pgx/v5/pgxpool"

// DefaultSources lists the feed's sources in production. Adding one is a new
// file implementing Source plus one line here.
//
// Still to plug in once their tables are on main: tasks (COL-001), blockers
// (COL-003), decisions (COL-004) and executions.
func DefaultSources(pool *pgxpool.Pool) []Source {
	return []Source{
		messageSource{pool: pool},
	}
}
