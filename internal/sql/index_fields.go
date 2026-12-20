package sql

import (
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// filterIndexFields extracts field names that appear in actual equality or
// range predicates of a compiled MongoDB filter document. Only filter
// conditions are inspected (never projections or sorts); unsupported forms
// such as regex, negation, $expr, or $nor yield no field suggestions.
func filterIndexFields(filter bson.D) []string {
	// $or branches cannot be served by one combined compound-index suggestion;
	// avoid misleading advice and leave the candidate list empty.
	if filterContainsOr(filter) {
		return nil
	}
	var fields []string
	seen := make(map[string]bool)
	add := func(field string) {
		if field == "" || strings.HasPrefix(field, "$") || seen[field] {
			return
		}
		seen[field] = true
		fields = append(fields, field)
	}

	var walk func(bson.D)
	walk = func(doc bson.D) {
		for _, elem := range doc {
			switch elem.Key {
			case "$and", "$or":
				for _, sub := range toDocList(elem.Value) {
					walk(sub)
				}
			case "$expr", "$nor", "$where", "$text", "$jsonSchema":
				continue
			}
			if strings.HasPrefix(elem.Key, "$") {
				continue
			}
			if conditionSupportsIndex(elem.Value) {
				add(elem.Key)
			}
		}
	}

	walk(filter)
	return fields
}

func filterContainsOr(v any) bool {
	switch node := v.(type) {
	case bson.D:
		for _, elem := range node {
			if elem.Key == "$or" || filterContainsOr(elem.Value) {
				return true
			}
		}
	case bson.M:
		for k, val := range node {
			if k == "$or" || filterContainsOr(val) {
				return true
			}
		}
	case map[string]any:
		for k, val := range node {
			if k == "$or" || filterContainsOr(val) {
				return true
			}
		}
	case bson.A:
		for _, item := range node {
			if filterContainsOr(item) {
				return true
			}
		}
	case []any:
		for _, item := range node {
			if filterContainsOr(item) {
				return true
			}
		}
	case []bson.D:
		for _, item := range node {
			if filterContainsOr(item) {
				return true
			}
		}
	}
	return false
}

func toDocList(v any) []bson.D {
	switch list := v.(type) {
	case bson.A:
		out := make([]bson.D, 0, len(list))
		for _, item := range list {
			if d, ok := item.(bson.D); ok {
				out = append(out, d)
			}
		}
		return out
	case []bson.D:
		return list
	case []any:
		out := make([]bson.D, 0, len(list))
		for _, item := range list {
			if d, ok := item.(bson.D); ok {
				out = append(out, d)
			}
		}
		return out
	case bson.D:
		return []bson.D{list}
	default:
		return nil
	}
}

// conditionSupportsIndex reports whether a field condition is an equality or
// range predicate that an index could accelerate.
func conditionSupportsIndex(v any) bool {
	opDoc, isDoc := v.(bson.D)
	if !isDoc {
		// Plain scalar equality (including null) or a direct regex/object value.
		if _, isRegex := v.(bson.Regex); isRegex {
			return false
		}
		return true
	}
	if len(opDoc) == 0 {
		return false
	}
	hasOperator := false
	for _, elem := range opDoc {
		if !strings.HasPrefix(elem.Key, "$") {
			// Embedded document used as an equality literal.
			if hasOperator {
				return false
			}
			continue
		}
		hasOperator = true
		switch elem.Key {
		case "$eq", "$gt", "$gte", "$lt", "$lte", "$in":
			// Supported equality/range operators.
		default:
			return false
		}
	}
	return hasOperator || len(opDoc) > 0
}

// baseFilterDoc returns the compiled filter that applies to the query's base
// collection for Find and Aggregate plans. Later pipeline stages (e.g. HAVING
// $match after $group or join-only filters) are not base collection filters.
func (p *Plan) baseFilterDoc() bson.D {
	if p.Kind == PlanFind {
		return p.Filter
	}
	if p.Kind != PlanAggregate {
		return nil
	}
	for _, stage := range p.Pipeline {
		for _, elem := range stage {
			switch elem.Key {
			case "$match":
				if d, ok := elem.Value.(bson.D); ok {
					return d
				}
				return nil
			case "$lookup", "$group", "$unwind", "$addFields", "$sort", "$project", "$limit", "$skip", "$unset":
				return nil
			}
		}
	}
	return nil
}
