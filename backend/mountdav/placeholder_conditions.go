package mountdav

import (
	"context"
	"errors"

	"TDrive/backend/mountfs"
)

// placeholderConditionsHold evaluates a request's ETag conditions against an
// uncommitted placeholder. The placeholder exists and carries the entity tag
// its PROPFIND reports, so the rules are the ones the coordinator applies to
// a committed resource. Lock-token terms were confirmed by the time this
// runs, and other resources named by an If header are read from the
// committed projection.
//
// A request that fails these conditions must not be short-circuited against
// the placeholder; RFC 4918 requires 412 exactly as it would for a file.
func (application *readApplication) placeholderConditionsHold(ctx context.Context, conditions MutationConditions, path string) bool {
	clean, err := cleanWebDAVName(path)
	if err != nil {
		return false
	}
	placeholder, ok := application.fs.pendingEntry(clean)
	if !ok {
		return false
	}
	etag, err := EntryETag(ctx, placeholder)
	if err != nil {
		return false
	}
	if !ifMatchHolds(conditions.IfMatch, true, etag) || !ifNoneMatchHolds(conditions.IfNoneMatch, true, etag) {
		return false
	}
	if len(conditions.DAVIf) == 0 {
		return true
	}

	matched := make(map[string]bool, len(conditions.DAVIf))
	for _, list := range conditions.DAVIf {
		exists, current := true, etag
		if list.ResourcePath != path && list.ResourcePath != clean {
			entry, err := application.fs.committedEntry(ctx, list.ResourcePath)
			switch {
			case err == nil:
				if current, err = EntryETag(ctx, entry); err != nil {
					return false
				}
			case errors.Is(err, mountfs.ErrNotFound):
				exists = false
			default:
				return false
			}
		}
		if davListHoldsForPlaceholder(list, exists, current) {
			matched[list.ResourcePath] = true
		} else if _, seen := matched[list.ResourcePath]; !seen {
			matched[list.ResourcePath] = false
		}
	}
	for _, holds := range matched {
		if !holds {
			return false
		}
	}
	return true
}

func ifMatchHolds(condition ETagConditions, exists bool, etag string) bool {
	if !condition.Present {
		return true
	}
	if condition.Any {
		return exists
	}
	if !exists {
		return false
	}
	for _, candidate := range condition.Tags {
		if !candidate.Weak && candidate.Opaque == opaqueETag(etag) {
			return true
		}
	}
	return false
}

func ifNoneMatchHolds(condition ETagConditions, exists bool, etag string) bool {
	if !condition.Present || !exists {
		return true
	}
	if condition.Any {
		return false
	}
	for _, candidate := range condition.Tags {
		if candidate.Opaque == opaqueETag(etag) {
			return false
		}
	}
	return true
}

// davListHoldsForPlaceholder ANDs the terms of one If-header list. A
// lock-token term counts as met: the token was confirmed before the caller
// got here.
func davListHoldsForPlaceholder(list DAVConditionList, exists bool, etag string) bool {
	if len(list.Conditions) == 0 {
		return false
	}
	for _, condition := range list.Conditions {
		matched := true
		if condition.ETag != nil {
			matched = exists && !condition.ETag.Weak && condition.ETag.Opaque == opaqueETag(etag)
		}
		if condition.Not {
			matched = !matched
		}
		if !matched {
			return false
		}
	}
	return true
}

func opaqueETag(value string) string {
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		return value[1 : len(value)-1]
	}
	return ""
}
