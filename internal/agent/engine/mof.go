package engine

import (
	"bytes"
	"regexp"
	"strings"
)

// ModuleRef is a module required by a MOF, parsed from its document headers.
type ModuleRef struct {
	Name    string
	Version string
}

// pragmaModuleRe matches the #pragma ModuleName/ModuleVersion lines the DSC
// compiler emits in a MOF document header (case-insensitive, quotes optional).
// The compiler writes the name either as `ModuleName` or `module`; both forms
// and the version are matched here.
var (
	pragmaModuleRe  = regexp.MustCompile(`(?i)^\s*#pragma\s+module(?:name)?\s*=\s*["']?([^"'\s]+)["']?`)
	pragmaVersionRe = regexp.MustCompile(`(?i)^\s*#pragma\s+moduleversion\s*=\s*["']?([^"'\s]+)["']?`)
)

// parseModules extracts the ModuleName/ModuleVersion pairs from a MOF document.
// It parses the #pragma lines the compiler writes; a MOF with no module pragma
// yields an empty list (a no-op for the module flow).
func parseModules(mof []byte) []ModuleRef {
	var out []ModuleRef
	var cur ModuleRef
	for _, raw := range bytes.Split(mof, []byte("\n")) {
		s := strings.TrimSpace(string(raw))
		if s == "" {
			continue
		}
		if m := pragmaModuleRe.FindStringSubmatch(s); m != nil {
			// A new module begins; flush any pending (name-only) module first.
			if cur.Name != "" {
				out = append(out, cur)
			}
			cur = ModuleRef{Name: m[1]}
			continue
		}
		if m := pragmaVersionRe.FindStringSubmatch(s); m != nil {
			if cur.Name != "" {
				cur.Version = m[1]
			}
			continue
		}
	}
	if cur.Name != "" {
		out = append(out, cur)
	}
	return out
}
