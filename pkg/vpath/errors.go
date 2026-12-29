package vpath

import (
	"errors"
	"fmt"
)

// Error classes returned by the vpath engine. Use errors.Is to classify errors.
var (
	ErrConfig               = errors.New("vpath config error")
	ErrVpathNotFound        = errors.New("vpath not found")
	ErrInvalidKey           = errors.New("invalid vpath key")
	ErrNotAllocated         = errors.New("vpath path not allocated")
	ErrInsufficientCapacity = errors.New("vpath insufficient capacity")
	ErrNoLocalProfile       = errors.New("no matching local profile")
	ErrState                = errors.New("vpath state error")
	ErrNoMount              = errors.New("no matching mount")
)

func errf(kind error, format string, args ...any) error {
	return fmt.Errorf("%w: %s", kind, fmt.Sprintf(format, args...))
}

func errwrap(kind, cause error, format string, args ...any) error {
	if cause == nil {
		return errf(kind, format, args...)
	}
	return fmt.Errorf("%w: %s: %w", kind, fmt.Sprintf(format, args...), cause)
}
