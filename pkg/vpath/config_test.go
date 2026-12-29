package vpath

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeTempFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return p
}

const validGlobalYAML = `kind: vpath-global
roots:
  - pool: p1
    path: /data/a
    quota_gb: 100
  - pool: p1
    path: /data/b
    quota_gb: 100
vpaths:
  v1:
    unit_size_gb: 11
    targets:
      - pool: p1
  v2:
    targets:
      - path: /data/fixed
        weight: 2
`

func TestLoadConfigValid(t *testing.T) {
	globalPath := writeTempFile(t, "global.yaml", validGlobalYAML)
	localPath := writeTempFile(t, "local.yaml", `kind: vpath-local
profiles:
  - cluster: c1
    nodes: "^n[0-9]+$"
    roots:
      - ${VPATH_TEST_ROOT}
`)
	t.Setenv("VPATH_TEST_ROOT", "/tmp/vpath-test")

	cfg, err := LoadConfig(globalPath, localPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Global.Kind != GlobalConfigKind {
		t.Fatalf("kind = %q", cfg.Global.Kind)
	}
	if len(cfg.Global.Roots) != 2 {
		t.Fatalf("roots = %d, want 2", len(cfg.Global.Roots))
	}
	v1, ok := cfg.Global.Vpaths["v1"]
	if !ok {
		t.Fatal("missing vpath v1")
	}
	if got := v1.Targets[0].Weight; got != 1 {
		t.Fatalf("default weight = %v, want 1", got)
	}
	v2 := cfg.Global.Vpaths["v2"]
	if got := v2.Targets[0].Weight; got != 2 {
		t.Fatalf("explicit weight = %v, want 2", got)
	}
	if cfg.Local == nil || len(cfg.Local.Profiles) != 1 || cfg.Local.Profiles[0].Roots[0] != "${VPATH_TEST_ROOT}" {
		t.Fatalf("unexpected local config: %+v", cfg.Local)
	}
}

func TestLoadConfigLocalOptional(t *testing.T) {
	globalPath := writeTempFile(t, "global.yaml", validGlobalYAML)
	cfg, err := LoadConfig(globalPath, "")
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Local != nil {
		t.Fatalf("local = %+v, want nil", cfg.Local)
	}
}

func TestLoadConfigInvalidGlobal(t *testing.T) {
	tests := []struct {
		name string
		yaml string
	}{
		{
			name: "wrong kind",
			yaml: `kind: other
vpaths:
  v1:
    targets:
      - path: /data/a
`,
		},
		{
			name: "unknown field",
			yaml: `kind: vpath-global
unknown: 1
vpaths:
  v1:
    targets:
      - path: /data/a
`,
		},
		{
			name: "relative root",
			yaml: `kind: vpath-global
roots:
  - pool: p1
    path: data/a
    quota_gb: 1
vpaths:
  v1:
    unit_size_gb: 1
    targets:
      - pool: p1
`,
		},
		{
			name: "trailing slash root",
			yaml: `kind: vpath-global
roots:
  - pool: p1
    path: /data/a/
    quota_gb: 1
vpaths:
  v1:
    unit_size_gb: 1
    targets:
      - pool: p1
`,
		},
		{
			name: "dotdot root",
			yaml: `kind: vpath-global
roots:
  - pool: p1
    path: /data/../a
    quota_gb: 1
vpaths:
  v1:
    unit_size_gb: 1
    targets:
      - pool: p1
`,
		},
		{
			name: "duplicate root path",
			yaml: `kind: vpath-global
roots:
  - pool: p1
    path: /data/a
    quota_gb: 1
  - pool: p2
    path: /data/a
    quota_gb: 1
vpaths:
  v1:
    unit_size_gb: 1
    targets:
      - pool: p1
  v2:
    unit_size_gb: 1
    targets:
      - pool: p2
`,
		},
		{
			name: "zero quota",
			yaml: `kind: vpath-global
roots:
  - pool: p1
    path: /data/a
    quota_gb: 0
vpaths:
  v1:
    unit_size_gb: 1
    targets:
      - pool: p1
`,
		},
		{
			name: "invalid pool name",
			yaml: `kind: vpath-global
roots:
  - pool: "bad pool"
    path: /data/a
    quota_gb: 1
vpaths:
  v1:
    unit_size_gb: 1
    targets:
      - pool: "bad pool"
`,
		},
		{
			name: "invalid vpath name",
			yaml: `kind: vpath-global
vpaths:
  "bad:name":
    targets:
      - path: /data/a
`,
		},
		{
			name: "no targets",
			yaml: `kind: vpath-global
vpaths:
  v1:
    targets: []
`,
		},
		{
			name: "both path and pool",
			yaml: `kind: vpath-global
roots:
  - pool: p1
    path: /data/a
    quota_gb: 1
vpaths:
  v1:
    unit_size_gb: 1
    targets:
      - path: /data/b
        pool: p1
`,
		},
		{
			name: "neither path nor pool",
			yaml: `kind: vpath-global
vpaths:
  v1:
    targets:
      - weight: 1
`,
		},
		{
			name: "explicit zero weight",
			yaml: `kind: vpath-global
vpaths:
  v1:
    targets:
      - path: /data/a
        weight: 0
`,
		},
		{
			name: "undefined pool",
			yaml: `kind: vpath-global
vpaths:
  v1:
    unit_size_gb: 1
    targets:
      - pool: missing
`,
		},
		{
			name: "pool target without unit size",
			yaml: `kind: vpath-global
roots:
  - pool: p1
    path: /data/a
    quota_gb: 1
vpaths:
  v1:
    targets:
      - pool: p1
`,
		},
		{
			name: "duplicate pool target",
			yaml: `kind: vpath-global
roots:
  - pool: p1
    path: /data/a
    quota_gb: 1
vpaths:
  v1:
    unit_size_gb: 1
    targets:
      - pool: p1
      - pool: p1
`,
		},
		{
			name: "path target overlaps root",
			yaml: `kind: vpath-global
roots:
  - pool: p1
    path: /data/a
    quota_gb: 1
vpaths:
  v1:
    unit_size_gb: 1
    targets:
      - pool: p1
  v2:
    targets:
      - path: /data/a
`,
		},
		{
			name: "duplicate path target across vpaths",
			yaml: `kind: vpath-global
vpaths:
  v1:
    targets:
      - path: /data/a
  v2:
    targets:
      - path: /data/a
`,
		},
		{
			name: "negative unit size",
			yaml: `kind: vpath-global
vpaths:
  v1:
    unit_size_gb: -1
    targets:
      - path: /data/a
`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeTempFile(t, "global.yaml", tt.yaml)
			_, err := LoadConfig(path, "")
			if err == nil {
				t.Fatal("expected error")
			}
			if !errors.Is(err, ErrConfig) {
				t.Fatalf("error = %v, want ErrConfig", err)
			}
		})
	}
}

func TestLoadConfigInvalidLocal(t *testing.T) {
	globalPath := writeTempFile(t, "global.yaml", validGlobalYAML)
	tests := []struct {
		name string
		yaml string
	}{
		{
			name: "wrong kind",
			yaml: `kind: other
profiles:
  - roots:
      - /tmp/a
`,
		},
		{
			name: "unknown field",
			yaml: `kind: vpath-local
unknown: 1
profiles:
  - roots:
      - /tmp/a
`,
		},
		{
			name: "no profiles",
			yaml: `kind: vpath-local
profiles: []
`,
		},
		{
			name: "invalid regex",
			yaml: `kind: vpath-local
profiles:
  - nodes: "["
    roots:
      - /tmp/a
`,
		},
		{
			name: "no roots",
			yaml: `kind: vpath-local
profiles:
  - nodes: "^n1$"
    roots: []
`,
		},
		{
			name: "malformed template",
			yaml: `kind: vpath-local
profiles:
  - roots:
      - ${TMP
`,
		},
		{
			name: "invalid template variable",
			yaml: `kind: vpath-local
profiles:
  - roots:
      - ${1BAD}
`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			localPath := writeTempFile(t, "local.yaml", tt.yaml)
			_, err := LoadConfig(globalPath, localPath)
			if err == nil {
				t.Fatal("expected error")
			}
			if !errors.Is(err, ErrConfig) {
				t.Fatalf("error = %v, want ErrConfig", err)
			}
		})
	}
}

func TestValidateConfigProgrammatic(t *testing.T) {
	cfg := &Config{
		Global: &GlobalConfig{
			Kind:  GlobalConfigKind,
			Roots: []Root{{Pool: "p1", Path: "/data/a", QuotaGB: 10}},
			Vpaths: map[string]Vpath{
				"v1": {UnitSizeGB: 5, Targets: []Target{{Pool: "p1", Weight: 1}}},
			},
		},
	}
	if err := ValidateConfig(cfg); err != nil {
		t.Fatalf("ValidateConfig: %v", err)
	}
	cfg.Global.Vpaths["v1"] = Vpath{Targets: []Target{{Pool: "p1", Weight: 1}}}
	if err := ValidateConfig(cfg); !errors.Is(err, ErrConfig) {
		t.Fatalf("want ErrConfig, got %v", err)
	}
}
