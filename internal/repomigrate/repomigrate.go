// Package repomigrate defines repository-content migration strategies.
package repomigrate

import "context"

// RepoMigrator migrates repository contents from Source to Target.
type RepoMigrator interface {
	Migrate(context.Context, Request) (Result, error)
}

// Request identifies the source and target repositories for one migration.
type Request struct {
	Source Repository
	Target Repository
}

// Repository identifies a repository without requiring a network client.
type Repository struct {
	Locator string
}

// Result describes the repository-content work performed by a migrator.
type Result struct {
	Outcome      Outcome
	ContentMoved bool
}

// Outcome is the deterministic result of a repository-content migration.
type Outcome string

const (
	// OutcomeSucceeded means the requested content operation completed.
	OutcomeSucceeded Outcome = "succeeded"
	// OutcomeSkipped means the strategy intentionally performed no operation.
	OutcomeSkipped Outcome = "skipped"
)

// None is the no-op repository-content migration strategy.
type None struct{}

var _ RepoMigrator = None{}

// Migrate intentionally leaves repository contents untouched.
func (None) Migrate(ctx context.Context, _ Request) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	return Result{Outcome: OutcomeSkipped}, nil
}
