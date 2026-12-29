package scaleboxstore

import (
	"database/sql"
	"errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestIsNotFound(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"sql.ErrNoRows", sql.ErrNoRows, true},
		{"grpc NotFound", status.Error(codes.NotFound, "variable not found"), true},
		{"grpc Internal with no-rows message", status.Error(codes.Internal, "get variable: sql: no rows in result set"), true},
		{"plain unrelated", errors.New("connection refused"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isNotFound(tc.err); got != tc.want {
				t.Fatalf("isNotFound(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
