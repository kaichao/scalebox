// Package vpath provides stateless path mapping and quota-aware allocation for
// application data roots. It maps a vpath name and relative key to a physical
// path, using shared variables for path records and semaphores for A1 capacity
// ledgers.
package vpath

import (
	"bytes"
	"fmt"
	"io"
	"os"

	"gopkg.in/yaml.v3"
)

const (
	GlobalConfigKind = "vpath-global"
	LocalConfigKind  = "vpath-local"
)

// Config holds the global and optional local vpath schemas.
type Config struct {
	Global *GlobalConfig
	Local  *LocalConfig
}

// GlobalConfig defines A1 pool members and the vpaths exposed by an app.
type GlobalConfig struct {
	Kind   string           `yaml:"kind"`
	Roots  []Root           `yaml:"roots"`
	Vpaths map[string]Vpath `yaml:"vpaths"`
}

// Root is a member of an A1 aggregate pool.
type Root struct {
	Pool    string `yaml:"pool"`
	Path    string `yaml:"path"`
	QuotaGB int    `yaml:"quota_gb"`
}

// Vpath defines a logical storage name, its unit size, and weighted targets.
type Vpath struct {
	UnitSizeGB int      `yaml:"unit_size_gb,omitempty"`
	Targets    []Target `yaml:"targets"`
}

// Target is either a fixed path target or an A1 pool target.
type Target struct {
	Path   string  `yaml:"path,omitempty"`
	Pool   string  `yaml:"pool,omitempty"`
	Weight float64 `yaml:"weight,omitempty"`
}

// LocalConfig selects node-local root templates by cluster and hostname.
type LocalConfig struct {
	Kind     string    `yaml:"kind"`
	Profiles []Profile `yaml:"profiles"`
}

// Profile is a local root profile. Empty Cluster or Nodes matches anything.
type Profile struct {
	Cluster string   `yaml:"cluster,omitempty"`
	Nodes   string   `yaml:"nodes,omitempty"`
	Roots   []string `yaml:"roots"`
}

type rawGlobalConfig struct {
	Kind   string              `yaml:"kind"`
	Roots  []rawRoot           `yaml:"roots"`
	Vpaths map[string]rawVpath `yaml:"vpaths"`
}

type rawRoot struct {
	Pool    string `yaml:"pool"`
	Path    string `yaml:"path"`
	QuotaGB int    `yaml:"quota_gb"`
}

type rawVpath struct {
	UnitSizeGB int         `yaml:"unit_size_gb"`
	Targets    []rawTarget `yaml:"targets"`
}

type rawTarget struct {
	Path   string   `yaml:"path"`
	Pool   string   `yaml:"pool"`
	Weight *float64 `yaml:"weight"`
}

type rawLocalConfig struct {
	Kind     string       `yaml:"kind"`
	Profiles []rawProfile `yaml:"profiles"`
}

type rawProfile struct {
	Cluster string   `yaml:"cluster"`
	Nodes   string   `yaml:"nodes"`
	Roots   []string `yaml:"roots"`
}

func (r *rawGlobalConfig) toConfig() *GlobalConfig {
	g := &GlobalConfig{
		Kind:   r.Kind,
		Vpaths: make(map[string]Vpath, len(r.Vpaths)),
	}
	for _, root := range r.Roots {
		g.Roots = append(g.Roots, Root{
			Pool:    root.Pool,
			Path:    root.Path,
			QuotaGB: root.QuotaGB,
		})
	}
	for name, rv := range r.Vpaths {
		vp := Vpath{UnitSizeGB: rv.UnitSizeGB}
		for _, rt := range rv.Targets {
			weight := 1.0
			if rt.Weight != nil {
				weight = *rt.Weight
			}
			vp.Targets = append(vp.Targets, Target{
				Path:   rt.Path,
				Pool:   rt.Pool,
				Weight: weight,
			})
		}
		g.Vpaths[name] = vp
	}
	return g
}

func (r *rawLocalConfig) toConfig() *LocalConfig {
	l := &LocalConfig{Kind: r.Kind}
	for _, rp := range r.Profiles {
		l.Profiles = append(l.Profiles, Profile{
			Cluster: rp.Cluster,
			Nodes:   rp.Nodes,
			Roots:   rp.Roots,
		})
	}
	return l
}

// LoadConfig reads, parses, and validates the global and optional local schemas.
// localPath may be empty when only global operations are used.
func LoadConfig(globalPath, localPath string) (*Config, error) {
	if globalPath == "" {
		return nil, errf(ErrConfig, "global config path is empty")
	}

	globalData, err := os.ReadFile(globalPath)
	if err != nil {
		return nil, errwrap(ErrConfig, err, "read global config %q", globalPath)
	}
	var rg rawGlobalConfig
	if err := decodeStrictYAML(globalData, &rg); err != nil {
		return nil, errwrap(ErrConfig, err, "parse global config %q", globalPath)
	}

	cfg := &Config{Global: rg.toConfig()}
	if localPath != "" {
		localData, err := os.ReadFile(localPath)
		if err != nil {
			return nil, errwrap(ErrConfig, err, "read local config %q", localPath)
		}
		var rl rawLocalConfig
		if err := decodeStrictYAML(localData, &rl); err != nil {
			return nil, errwrap(ErrConfig, err, "parse local config %q", localPath)
		}
		cfg.Local = rl.toConfig()
	}

	if err := ValidateConfig(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

func decodeStrictYAML(data []byte, out any) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)

	if err := dec.Decode(out); err != nil {
		if err == io.EOF {
			return fmt.Errorf("empty YAML document")
		}
		return err
	}

	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("multiple YAML documents are not supported")
		}
		return err
	}
	return nil
}
