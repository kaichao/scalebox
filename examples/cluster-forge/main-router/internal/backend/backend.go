package backend

import (
	"context"
	"strings"

	"github.com/kaichao/gopkg/errors"
)

// SubmitRequest describes one node allocation request sent to an external
// resource manager.
type SubmitRequest struct {
	Cluster    string
	JobName    string
	NumNodes   int
	Partition  string
	Account    string
	TimeLimit  string
	Command    string
	CpuOnly    bool
	MinTmpGb   int
	MinTmpfsGb int
}

// SubmitResult is returned after a job is submitted successfully.
type SubmitResult struct {
	JobID    string
	JobName  string
	NumNodes int
}

// CancelRequest identifies a job to cancel. JobID takes priority over JobName.
type CancelRequest struct {
	Cluster string
	JobName string
	JobID   string
}

// Backend abstracts the external resource manager (e.g. slurm).
type Backend interface {
	// Name returns the backend type name.
	Name() string
	// Submit requests nodes and returns the submitted job identity.
	Submit(ctx context.Context, req SubmitRequest) (SubmitResult, error)
	// JobName resolves the job name of a submitted job.
	JobName(ctx context.Context, jobID string) (string, error)
	// Cancel requests cancellation of a job by id or by job name.
	Cancel(ctx context.Context, req CancelRequest) error
}

// New creates a backend by type. Empty type defaults to slurm.
func New(backendType string) (Backend, error) {
	switch strings.ToLower(strings.TrimSpace(backendType)) {
	case "", "slurm":
		return newSlurm()
	default:
		return nil, errors.E(2, "unsupported cluster backend",
			"backend-type", backendType)
	}
}
