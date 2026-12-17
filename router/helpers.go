package router

import (
	"github.com/yekern/axon/router/internal/metadata"
	"github.com/yekern/axon/router/internal/pathmatch"
)

// Thin adapters for in-package callers/tests; pure helpers live in internal
// packages so the public router facade stays independent of implementation.
func normalizePattern(path string) string { return pathmatch.NormalizePattern(path) }

func fillParams(pattern string, params map[string]string) (string, error) {
	return pathmatch.FillParams(pattern, params)
}

func resourceBase(path string) string { return metadata.ResourceBase(path) }

func resourceName(base string) string { return metadata.ResourceName(base) }

func resourceQualifiedName(base string) string { return metadata.ResourceQualifiedName(base) }

func joinResourcePath(base, suffix string) string { return metadata.JoinResourcePath(base, suffix) }
