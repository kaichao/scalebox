// Package scaleboxstore implements vpath.Store using Scalebox coordination
// variables and semaphores through the shared gRPC client.
package scaleboxstore

import (
	"context"
	"database/sql"
	stderrors "errors"
	"fmt"
	"strings"
	"time"

	"github.com/kaichao/scalebox/pkg/client"
	pb "github.com/kaichao/scalebox/pkg/pb"
	"github.com/kaichao/scalebox/pkg/vpath"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Store is a vpath.Store bound to one app_id.
type Store struct {
	appID int
}

// New creates a Scalebox-backed store for appID.
func New(appID int) *Store {
	return &Store{appID: appID}
}

func withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, 10*time.Second)
}

// GetVar returns an empty string when the variable does not exist.
func (s *Store) GetVar(ctx context.Context, name string) (string, error) {
	c, err := client.Default()
	if err != nil {
		return "", fmt.Errorf("get client: %w", err)
	}
	reqCtx, cancel := withTimeout(ctx)
	defer cancel()
	resp, err := c.Coordination.GetVariable(reqCtx, &pb.GetVariableRequest{
		AppId: int32(s.appID),
		Name:  name,
	})
	if err != nil {
		if isNotFound(err) {
			return "", nil
		}
		return "", fmt.Errorf("get variable %q: %w", name, err)
	}
	return resp.Value, nil
}

func (s *Store) SetVar(ctx context.Context, name, value string) error {
	c, err := client.Default()
	if err != nil {
		return fmt.Errorf("get client: %w", err)
	}
	reqCtx, cancel := withTimeout(ctx)
	defer cancel()
	_, err = c.Coordination.SetVariable(reqCtx, &pb.SetVariableRequest{
		AppId: int32(s.appID),
		Name:  name,
		Value: value,
	})
	if err != nil {
		return fmt.Errorf("set variable %q: %w", name, err)
	}
	return nil
}

func (s *Store) ListVars(ctx context.Context, prefix string) ([]vpath.Var, error) {
	c, err := client.Default()
	if err != nil {
		return nil, fmt.Errorf("get client: %w", err)
	}
	reqCtx, cancel := withTimeout(ctx)
	defer cancel()
	resp, err := c.Coordination.ListVariables(reqCtx, &pb.ListVariablesRequest{
		AppId:    int32(s.appID),
		Prefix:   prefix,
		LeafOnly: false,
	})
	if err != nil {
		return nil, fmt.Errorf("list variables with prefix %q: %w", prefix, err)
	}
	vars := make([]vpath.Var, 0, len(resp.Nodes))
	for _, node := range resp.Nodes {
		if node.Value == "" || !strings.HasPrefix(node.Name, prefix) {
			continue
		}
		vars = append(vars, vpath.Var{Name: node.Name, Value: node.Value})
	}
	return vars, nil
}

func (s *Store) ListSemas(ctx context.Context, prefix string) ([]vpath.Sema, error) {
	c, err := client.Default()
	if err != nil {
		return nil, fmt.Errorf("get client: %w", err)
	}
	reqCtx, cancel := withTimeout(ctx)
	defer cancel()
	resp, err := c.Coordination.ListSemaphores(reqCtx, &pb.ListSemaphoresRequest{
		AppId:    int32(s.appID),
		Prefix:   prefix,
		LeafOnly: false,
	})
	if err != nil {
		return nil, fmt.Errorf("list semaphores with prefix %q: %w", prefix, err)
	}
	semas := make([]vpath.Sema, 0, len(resp.Nodes))
	for _, node := range resp.Nodes {
		if !strings.HasPrefix(node.Name, prefix) {
			continue
		}
		semas = append(semas, vpath.Sema{Name: node.Name, Value: int(node.Value)})
	}
	return semas, nil
}

// AddSema adjusts an existing semaphore. It does not auto-create missing ones.
func (s *Store) AddSema(ctx context.Context, name string, delta int) (int, error) {
	c, err := client.Default()
	if err != nil {
		return 0, fmt.Errorf("get client: %w", err)
	}
	reqCtx, cancel := withTimeout(ctx)
	defer cancel()
	resp, err := c.Coordination.UpdateSemaphore(reqCtx, &pb.UpdateSemaphoreRequest{
		AppId: int32(s.appID),
		Name:  name,
		Delta: int32(delta),
	})
	if err != nil {
		return 0, fmt.Errorf("update semaphore %q by %d: %w", name, delta, err)
	}
	return int(resp.Value), nil
}

func (s *Store) CreateSemaIfMissing(ctx context.Context, name string, value int) error {
	c, err := client.Default()
	if err != nil {
		return fmt.Errorf("get client: %w", err)
	}

	getCtx, getCancel := withTimeout(ctx)
	_, getErr := c.Coordination.GetSemaphore(getCtx, &pb.GetSemaphoreRequest{
		AppId: int32(s.appID),
		Name:  name,
	})
	getCancel()
	if getErr == nil {
		return nil
	}
	if !isNotFound(getErr) {
		return fmt.Errorf("check semaphore %q: %w", name, getErr)
	}

	createCtx, createCancel := withTimeout(ctx)
	defer createCancel()
	_, err = c.Coordination.CreateSemaphore(createCtx, &pb.CreateSemaphoreRequest{
		AppId: int32(s.appID),
		Name:  name,
		Value: int32(value),
	})
	if err != nil {
		return fmt.Errorf("create semaphore %q: %w", name, err)
	}
	return nil
}

const noRowsMsg = "sql: no rows in result set"

func isNotFound(err error) bool {
	if err == nil {
		return false
	}
	if stderrors.Is(err, sql.ErrNoRows) {
		return true
	}
	if status.Code(err) == codes.NotFound {
		return true
	}
	return strings.Contains(status.Convert(err).Message(), noRowsMsg)
}
