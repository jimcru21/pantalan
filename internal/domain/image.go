package domain

import "strings"

// ImageName is the repository of the image reference ref, as docker reads
// it: ref without its tag or digest ("ghcr.io/acme/api" for
// "ghcr.io/acme/api:1.4").
func ImageName(ref string) string {
	ref, _, _ = strings.Cut(ref, "@")
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		ref = ref[:i]
	}
	return ref
}

// ImageRegistry is the registry host of the image reference ref, as
// docker reads it: its first path component when that has a "." or ":"
// or is localhost, else "", Docker Hub.
func ImageRegistry(ref string) string {
	host, _, ok := strings.Cut(ref, "/")
	if ok && (strings.ContainsAny(host, ".:") || host == "localhost") {
		return host
	}
	return ""
}
