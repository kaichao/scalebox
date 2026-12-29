package vpath

import (
	"regexp"
	"strings"
)

// matchLocalProfile returns the unique profile matching cluster and hostname.
// A nil result without error means zero profiles matched.
func matchLocalProfile(local *LocalConfig, cluster, hostname string) (*Profile, error) {
	if local == nil {
		return nil, nil
	}
	var matched *Profile
	for i := range local.Profiles {
		p := &local.Profiles[i]
		if p.Cluster != "" && p.Cluster != cluster {
			continue
		}
		if p.Nodes != "" {
			re, err := regexp.Compile(p.Nodes)
			if err != nil {
				return nil, errwrap(ErrConfig, err, "compile local profile nodes regex %q", p.Nodes)
			}
			if !re.MatchString(hostname) {
				continue
			}
		}
		if matched != nil {
			return nil, errf(ErrConfig, "multiple local profiles match cluster %q hostname %q", cluster, hostname)
		}
		matched = p
	}
	return matched, nil
}

func resolveLocalRoots(p *Profile) ([]string, error) {
	if p == nil {
		return nil, errf(ErrNoLocalProfile, "no local profile configured for this node")
	}
	seen := make(map[string]bool)
	roots := make([]string, 0, len(p.Roots))
	for _, tpl := range p.Roots {
		expanded, err := expandRootTemplate(tpl)
		if err != nil {
			return nil, err
		}
		if seen[expanded] {
			continue
		}
		seen[expanded] = true
		roots = append(roots, expanded)
	}
	if len(roots) == 0 {
		return nil, errf(ErrConfig, "local profile roots are empty after expansion")
	}
	return roots, nil
}

func expandRootTemplate(tpl string) (string, error) {
	if err := validateTemplateSyntax(tpl); err != nil {
		return "", err
	}
	var b strings.Builder
	for i := 0; i < len(tpl); {
		if isTemplateVarStart(tpl, i) {
			rel := strings.IndexByte(tpl[i+2:], '}')
			name := tpl[i+2 : i+2+rel]
			val, ok := lookupEnv(name)
			if !ok || val == "" {
				return "", errf(ErrConfig, "local root template %q: environment variable %q is missing or empty", tpl, name)
			}
			b.WriteString(val)
			i = i + 2 + rel + 1
			continue
		}
		b.WriteByte(tpl[i])
		i++
	}
	expanded := b.String()
	if err := validateRootPath(expanded); err != nil {
		return "", errwrap(ErrConfig, err, "expanded local root template %q", tpl)
	}
	return expanded, nil
}
