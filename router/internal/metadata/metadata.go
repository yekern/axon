// Package metadata contains pure route-resource naming helpers. It must not
// import the public router facade.
package metadata

import "strings"

// ResourceBase normalizes a resource path to a leading slash and no trailing.
func ResourceBase(path string) string {
	return "/" + strings.Trim(path, "/")
}

// ResourceName returns the simple final path segment name ("root" for "/").
func ResourceName(base string) string {
	if base == "/" {
		return "root"
	}
	return base[strings.LastIndexByte(base, '/')+1:]
}

// ResourceQualifiedName builds the path-qualified resource name.
func ResourceQualifiedName(base string) string {
	trimmed := strings.Trim(base, "/")
	if trimmed == "" {
		return "root"
	}
	parts := strings.Split(trimmed, "/")
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" || part == ":id" || part == "*" {
			part = "route"
		}
		parts[i] = part
	}
	return strings.Join(parts, ".")
}

// JoinResourcePath appends a suffix to a normalized resource base.
func JoinResourcePath(base, suffix string) string {
	if suffix == "" {
		return base
	}
	if base == "/" {
		return "/" + suffix
	}
	return base + "/" + suffix
}
