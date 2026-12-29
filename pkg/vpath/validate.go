package vpath

import (
	"fmt"
	"math"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

var (
	validNameRE = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	envNameRE   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// ValidateConfig validates a global config and, when present, a local config.
func ValidateConfig(cfg *Config) error {
	if cfg == nil || cfg.Global == nil {
		return errf(ErrConfig, "global config is required")
	}
	if err := validateGlobalConfig(cfg.Global); err != nil {
		return err
	}
	if cfg.Local != nil {
		if err := validateLocalConfig(cfg.Local); err != nil {
			return err
		}
	}
	return nil
}

func validateGlobalConfig(g *GlobalConfig) error {
	if g.Kind != GlobalConfigKind {
		return errf(ErrConfig, "global config kind is %q, want %q", g.Kind, GlobalConfigKind)
	}
	if len(g.Vpaths) == 0 {
		return errf(ErrConfig, "global config defines no vpaths")
	}

	pools := make(map[string]bool)
	usedPaths := make(map[string]string)
	for i, root := range g.Roots {
		if err := validatePoolName(root.Pool); err != nil {
			return errwrap(ErrConfig, err, "roots[%d]", i)
		}
		if err := validateRootPath(root.Path); err != nil {
			return errwrap(ErrConfig, err, "roots[%d]", i)
		}
		if root.QuotaGB <= 0 {
			return errf(ErrConfig, "roots[%d] pool %q path %q quota_gb must be > 0", i, root.Pool, root.Path)
		}
		if prev, ok := usedPaths[root.Path]; ok {
			return errf(ErrConfig, "path %q is duplicated: %s and roots[%d]", root.Path, prev, i)
		}
		usedPaths[root.Path] = fmt.Sprintf("roots[%d] pool %q", i, root.Pool)
		pools[root.Pool] = true
	}

	names := make([]string, 0, len(g.Vpaths))
	for name := range g.Vpaths {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		vp := g.Vpaths[name]
		if err := validateVpathNameConfig(name); err != nil {
			return err
		}
		if len(vp.Targets) == 0 {
			return errf(ErrConfig, "vpath %q has no targets", name)
		}
		if vp.UnitSizeGB < 0 {
			return errf(ErrConfig, "vpath %q unit_size_gb must be >= 0", name)
		}

		hasPool := false
		seenTargets := make(map[string]bool)
		for j, t := range vp.Targets {
			hasPath := t.Path != ""
			hasPoolTarget := t.Pool != ""
			if hasPath == hasPoolTarget {
				return errf(ErrConfig, "vpath %q targets[%d] must have exactly one of path or pool", name, j)
			}
			if math.IsNaN(t.Weight) || math.IsInf(t.Weight, 0) || t.Weight <= 0 {
				return errf(ErrConfig, "vpath %q targets[%d] weight must be > 0", name, j)
			}

			if hasPath {
				if err := validateRootPath(t.Path); err != nil {
					return errwrap(ErrConfig, err, "vpath %q targets[%d]", name, j)
				}
				key := "path:" + t.Path
				if seenTargets[key] {
					return errf(ErrConfig, "vpath %q has duplicate path target %q", name, t.Path)
				}
				seenTargets[key] = true
				if prev, ok := usedPaths[t.Path]; ok {
					return errf(ErrConfig, "path %q is used by both %s and vpath %q targets[%d]", t.Path, prev, name, j)
				}
				usedPaths[t.Path] = fmt.Sprintf("vpath %q targets[%d]", name, j)
				continue
			}

			hasPool = true
			if err := validatePoolName(t.Pool); err != nil {
				return errwrap(ErrConfig, err, "vpath %q targets[%d]", name, j)
			}
			if !pools[t.Pool] {
				return errf(ErrConfig, "vpath %q targets[%d] refers to undefined pool %q", name, j, t.Pool)
			}
			key := "pool:" + t.Pool
			if seenTargets[key] {
				return errf(ErrConfig, "vpath %q has duplicate pool target %q", name, t.Pool)
			}
			seenTargets[key] = true
		}
		if hasPool && vp.UnitSizeGB <= 0 {
			return errf(ErrConfig, "vpath %q unit_size_gb must be > 0 when it has a pool target", name)
		}
	}
	return nil
}

func validateLocalConfig(l *LocalConfig) error {
	if l.Kind != LocalConfigKind {
		return errf(ErrConfig, "local config kind is %q, want %q", l.Kind, LocalConfigKind)
	}
	if len(l.Profiles) == 0 {
		return errf(ErrConfig, "local config defines no profiles")
	}
	for i, p := range l.Profiles {
		if len(p.Roots) == 0 {
			return errf(ErrConfig, "profiles[%d] has no roots", i)
		}
		if p.Nodes != "" {
			if _, err := regexp.Compile(p.Nodes); err != nil {
				return errwrap(ErrConfig, err, "profiles[%d] nodes regex %q", i, p.Nodes)
			}
		}
		for j, tpl := range p.Roots {
			if err := validateTemplateSyntax(tpl); err != nil {
				return errwrap(ErrConfig, err, "profiles[%d] roots[%d]", i, j)
			}
		}
	}
	return nil
}

func validatePoolName(name string) error {
	if name == "" || !validNameRE.MatchString(name) {
		return errf(ErrConfig, "invalid pool name %q: must match %s", name, validNameRE.String())
	}
	return nil
}

func validateVpathNameConfig(name string) error {
	if name == "" || !validNameRE.MatchString(name) {
		return errf(ErrConfig, "invalid vpath name %q: must match %s", name, validNameRE.String())
	}
	return nil
}

func validName(name string) bool {
	return name != "" && validNameRE.MatchString(name)
}

func validateRootPath(p string) error {
	if p == "" {
		return errf(ErrConfig, "path is empty")
	}
	if hasControl(p) {
		return errf(ErrConfig, "path %q contains control characters", p)
	}
	if !strings.HasPrefix(p, "/") || p == "/" {
		return errf(ErrConfig, "path %q must be an absolute non-root path", p)
	}
	if strings.HasSuffix(p, "/") {
		return errf(ErrConfig, "path %q must not have a trailing slash", p)
	}
	if path.Clean(p) != p {
		return errf(ErrConfig, "path %q is not normalized", p)
	}
	return nil
}

func hasControl(s string) bool {
	return strings.IndexFunc(s, unicode.IsControl) >= 0
}

func validateTemplateSyntax(tpl string) error {
	if tpl == "" {
		return errf(ErrConfig, "root template is empty")
	}
	for i := 0; i < len(tpl); {
		if tpl[i] == '$' && i+1 < len(tpl) && tpl[i+1] == '{' {
			rel := strings.IndexByte(tpl[i+2:], '}')
			if rel < 0 {
				return errf(ErrConfig, "unclosed template variable in %q", tpl)
			}
			name := tpl[i+2 : i+2+rel]
			if !envNameRE.MatchString(name) {
				return errf(ErrConfig, "invalid template variable %q in %q", name, tpl)
			}
			i = i + 2 + rel + 1
			continue
		}
		i++
	}
	return nil
}

// isTemplateVarStart reports whether s starts with "${".
func isTemplateVarStart(s string, i int) bool {
	return i+1 < len(s) && s[i] == '$' && s[i+1] == '{'
}
