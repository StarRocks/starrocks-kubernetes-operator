package controllers

import (
	"strings"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
)

// ParseNamespaces parses a comma-separated list of namespaces. Entries are trimmed, empty entries are dropped,
// and duplicates are removed while keeping the original order. An empty result means all namespaces.
func ParseNamespaces(namespaces string) []string {
	var result []string
	seen := map[string]struct{}{}
	for _, ns := range strings.Split(namespaces, ",") {
		ns = strings.TrimSpace(ns)
		if ns == "" {
			continue
		}
		if _, ok := seen[ns]; ok {
			continue
		}
		seen[ns] = struct{}{}
		result = append(result, ns)
	}
	return result
}

// SetWatchNamespaces restricts the manager's cache to the given namespaces.
//   - no namespace: watch all namespaces.
//   - one namespace: use Options.Namespace, same as before multiple namespaces were supported.
//   - more namespaces: use a multi-namespaced cache.
func SetWatchNamespaces(opts *ctrl.Options, namespaces []string) {
	switch len(namespaces) {
	case 0:
	case 1:
		opts.Namespace = namespaces[0]
	default:
		opts.NewCache = cache.MultiNamespacedCacheBuilder(namespaces)
	}
}
