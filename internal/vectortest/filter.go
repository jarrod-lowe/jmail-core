package vectortest

import "slices"

const (
	maxConstraints = 100
	// With more vectors than this that fit a filter, a search by meaning leaves some out. In the search trial, 100 were always
	// all there, and 300 never quite.
	maxWithFilter = 300
)

// fits says whether a vector with this metadata fits a filter.
type fits func(Object) bool

// filterOf reads a filter, and counts its conditions. It knows only the forms that core sends, and refuses any other.
func filterOf(filter any) (check fits, conditions int, ok bool) {
	parts, _ := filter.(Object)
	if len(parts) != 1 {
		return nil, 0, false
	}
	for name, value := range parts {
		if name == "$and" {
			return all(value)
		}
		return field(name, value)
	}
	return nil, 0, false
}

func all(value any) (check fits, conditions int, ok bool) {
	list, _ := value.([]any)
	var checks []fits
	for _, part := range list {
		one, n, ok := filterOf(part)
		if !ok {
			return nil, 0, false
		}
		checks, conditions = append(checks, one), conditions+n
	}
	return func(metadata Object) bool {
		return !slices.ContainsFunc(checks, func(one fits) bool { return !one(metadata) })
	}, conditions, len(checks) > 0
}

func field(name string, value any) (check fits, conditions int, ok bool) {
	operators, _ := value.(Object)
	var checks []fits
	for operator, wanted := range operators {
		switch limit, isNumber := wanted.(float64); {
		case operator == "$in":
			list, _ := wanted.([]any)
			if len(list) == 0 {
				return nil, 0, false
			}
			conditions += len(list)
			checks = append(checks, func(metadata Object) bool {
				return slices.ContainsFunc(valuesOf(metadata[name]), func(v any) bool { return slices.Contains(list, v) })
			})
		case operator == "$gte" && isNumber:
			conditions++
			checks = append(checks, func(metadata Object) bool { n, ok := metadata[name].(float64); return ok && n >= limit })
		case operator == "$lt" && isNumber:
			conditions++
			checks = append(checks, func(metadata Object) bool { n, ok := metadata[name].(float64); return ok && n < limit })
		default:
			return nil, 0, false
		}
	}
	return func(metadata Object) bool {
		return !slices.ContainsFunc(checks, func(one fits) bool { return !one(metadata) })
	}, conditions, len(checks) > 0
}

// valuesOf are those of a list, or a value alone.
func valuesOf(value any) []any {
	if list, ok := value.([]any); ok {
		return list
	}
	return []any{value}
}
