package bench

import "fmt"

// ToQdrantFilter converts ann-filtered-benchmark conditions into a Qdrant filter.
//
//	{"and": [{"a": {"match": {"value": 5}}}]}               -> {"must":   [{"key":"a","match":{"value":5}}]}
//	{"or":  [{"b": {"range": {"gt": 1, "lt": 9}}}]}           -> {"should": [{"key":"b","range":{...}}]}
//	{"and": [{"loc": {"geo": {"lat":..,"lon":..,"radius":..}}}]} -> geo_radius
func ToQdrantFilter(cond map[string]any) (map[string]any, error) {
	if len(cond) == 0 {
		return nil, nil
	}
	out := map[string]any{}
	for op, raw := range cond {
		var clause string
		switch op {
		case "and":
			clause = "must"
		case "or":
			clause = "should"
		default:
			return nil, fmt.Errorf("unsupported top-level condition operator %q", op)
		}
		items, ok := raw.([]any)
		if !ok {
			return nil, fmt.Errorf("%q must be a list", op)
		}
		conds := make([]any, 0, len(items))
		for _, it := range items {
			c, err := fieldCondition(it)
			if err != nil {
				return nil, err
			}
			conds = append(conds, c)
		}
		out[clause] = conds
	}
	return out, nil
}

func fieldCondition(item any) (map[string]any, error) {
	m, ok := item.(map[string]any)
	if !ok || len(m) != 1 {
		return nil, fmt.Errorf("condition must be an object with exactly one field: %v", item)
	}
	for field, raw := range m {
		if field == "and" || field == "or" {
			return ToQdrantFilter(m)
		}
		spec, ok := raw.(map[string]any)
		if !ok || len(spec) != 1 {
			return nil, fmt.Errorf("condition on %q must have exactly one operator", field)
		}
		for kind, v := range spec {
			switch kind {
			case "match":
				return map[string]any{"key": field, "match": v}, nil
			case "range":
				return map[string]any{"key": field, "range": v}, nil
			case "geo":
				g, ok := v.(map[string]any)
				if !ok {
					return nil, fmt.Errorf("geo condition on %q must be an object", field)
				}
				return map[string]any{"key": field, "geo_radius": map[string]any{
					"center": map[string]any{"lat": g["lat"], "lon": g["lon"]},
					"radius": g["radius"],
				}}, nil
			default:
				return nil, fmt.Errorf("unsupported condition %q on field %q", kind, field)
			}
		}
	}
	return nil, nil
}
