package vpath

import (
	"context"
	"path"
)

// Var is a shared variable entry. Empty values are treated as absent records.
type Var struct {
	Name  string
	Value string
}

// Sema is a semaphore entry with its current remaining value.
type Sema struct {
	Name  string
	Value int
}

// Store abstracts shared variables and semaphores. Adapters bind an app_id.
// GetVar returns an empty string for a missing variable (not an error).
// SetVar with an empty value clears the variable.
// ListVars ignores empty values.
type Store interface {
	GetVar(ctx context.Context, name string) (string, error)
	SetVar(ctx context.Context, name, value string) error
	ListVars(ctx context.Context, prefix string) ([]Var, error)
	ListSemas(ctx context.Context, prefix string) ([]Sema, error)
	AddSema(ctx context.Context, name string, delta int) (int, error)
	CreateSemaIfMissing(ctx context.Context, name string, value int) error
}

// pathClean is isolated so keys.go and tests use the same POSIX cleaning rules.
func pathClean(p string) string {
	return path.Clean(p)
}
