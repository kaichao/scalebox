package vpath

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

type memStore struct {
	mu    sync.Mutex
	vars  map[string]string
	semas map[string]int

	getVarErr     func(name string) error
	setVarErr     func(name, value string) error
	listVarsErr   error
	listSemasErr  error
	addSemaErr    func(name string, delta int) error
	createSemaErr func(name string, value int) error
}

func newMemStore() *memStore {
	return &memStore{
		vars:  make(map[string]string),
		semas: make(map[string]int),
	}
}

func (s *memStore) GetVar(ctx context.Context, name string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.getVarErr != nil {
		if err := s.getVarErr(name); err != nil {
			return "", err
		}
	}
	return s.vars[name], nil
}

func (s *memStore) SetVar(ctx context.Context, name, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.setVarErr != nil {
		if err := s.setVarErr(name, value); err != nil {
			return err
		}
	}
	s.vars[name] = value
	return nil
}

func (s *memStore) ListVars(ctx context.Context, prefix string) ([]Var, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listVarsErr != nil {
		return nil, s.listVarsErr
	}
	var out []Var
	for name, value := range s.vars {
		if stringHasPrefix(name, prefix) && value != "" {
			out = append(out, Var{Name: name, Value: value})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *memStore) ListSemas(ctx context.Context, prefix string) ([]Sema, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listSemasErr != nil {
		return nil, s.listSemasErr
	}
	var out []Sema
	for name, value := range s.semas {
		if stringHasPrefix(name, prefix) {
			out = append(out, Sema{Name: name, Value: value})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *memStore) AddSema(ctx context.Context, name string, delta int) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.addSemaErr != nil {
		if err := s.addSemaErr(name, delta); err != nil {
			return 0, err
		}
	}
	cur, ok := s.semas[name]
	if !ok {
		return 0, fmt.Errorf("semaphore %q not found", name)
	}
	cur += delta
	s.semas[name] = cur
	return cur, nil
}

func (s *memStore) CreateSemaIfMissing(ctx context.Context, name string, value int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.createSemaErr != nil {
		if err := s.createSemaErr(name, value); err != nil {
			return err
		}
	}
	if _, ok := s.semas[name]; ok {
		return nil
	}
	s.semas[name] = value
	return nil
}

func stringHasPrefix(s, prefix string) bool {
	return strings.HasPrefix(s, prefix)
}
