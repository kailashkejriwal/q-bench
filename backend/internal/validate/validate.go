// Package validate checks a UI run payload against the served schema, the catalog, and local dataset state.
// Rules mirror lib/config.ts validateConfig so errors map onto the UI's steps.
package validate

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"qbench/internal/contract"
)

func Run(schema contract.Schema, p contract.RunPayload, d *contract.CatalogDataset, local contract.LocalStatus) (contract.ResolvedConfig, []contract.FieldError) {
	var errs []contract.FieldError
	add := func(step, field, format string, args ...any) {
		errs = append(errs, contract.FieldError{Step: step, Field: field, Message: fmt.Sprintf(format, args...)})
	}
	res := contract.ResolvedConfig{QueryType: p.QueryType, FilterMode: p.FilterMode, DeploymentMode: p.Deployment.Mode}

	if p.SchemaVersion != schema.SchemaVersion {
		add("review", "schemaVersion", "Schema version %q is not supported (backend serves %q). Reload the page.", p.SchemaVersion, schema.SchemaVersion)
	}

	if msg := optionProblem(schema.DeploymentModes, p.Deployment.Mode, "Select a supported deployment mode."); msg != "" {
		add("deployment", "deploymentMode", "%s", msg)
	} else if p.Deployment.Mode == "standalone" && (p.Deployment.ShardNumber != nil || p.Deployment.ReplicationFactor != nil) {
		add("deployment", "deploymentMode", "shard_number and replication_factor are only valid for cluster deployments.")
	}

	if msg := optionProblem(schema.QueryTypes, p.QueryType, fmt.Sprintf("Query type %q is not supported by this backend.", p.QueryType)); msg != "" {
		add("queryType", "queryType", "%s", msg)
	}
	if msg := optionProblem(schema.FilterModes, p.FilterMode, "Select a filtering mode."); msg != "" {
		add("filtering", "filterMode", "%s", msg)
	}

	if d == nil {
		add("dataset", "dataset", "Dataset %q is not in the approved catalog.", p.DatasetID)
		return res, errs
	}
	if !slices.Contains(d.SupportedQueryTypes, p.QueryType) {
		add("dataset", "dataset", "Dataset %q does not support %s queries.", d.ID, p.QueryType)
	}
	if p.FilterMode == "filtered" && !d.SupportsFiltering {
		add("dataset", "dataset", "Dataset %q does not support filtered queries.", d.ID)
	}
	// Vector compatibility per query type.
	switch p.QueryType {
	case "dense":
		if len(d.Vectors) != 1 || d.Vectors[0].Kind != "dense" {
			add("dataset", "dataset", "Dataset %q must have a single dense vector for dense queries.", d.ID)
		}
	case "sparse":
		if len(d.Vectors) != 1 || d.Vectors[0].Kind != "sparse" {
			add("dataset", "dataset", "Dataset %q must have a single sparse vector for sparse queries.", d.ID)
		}
		if d.Vectors[0].Sparse == nil {
			// Allow missing sparse profile but warn via dataset metadata; still valid for V1 versioned artifacts.
		}
	case "hybrid":
		if len(d.Vectors) != 2 {
			add("dataset", "dataset", "Dataset %q must have paired dense and sparse vectors for hybrid queries.", d.ID)
		} else {
			hasDense, hasSparse := false, false
			names := map[string]bool{}
			for _, v := range d.Vectors {
				if names[v.Name] {
					add("dataset", "dataset", "Dataset %q has duplicate vector name %q.", d.ID, v.Name)
				}
				names[v.Name] = true
				if v.Kind == "dense" {
					hasDense = true
				}
				if v.Kind == "sparse" {
					hasSparse = true
				}
			}
			if !hasDense || !hasSparse {
				add("dataset", "dataset", "Dataset %q must include one dense and one sparse vector for hybrid queries.", d.ID)
			}
		}
	}
	switch local.Status {
	case contract.LocalReady:
	case contract.LocalDownloading:
		add("dataset", "dataset", "Dataset %q is still downloading; wait until it is ready.", d.ID)
	case contract.LocalFailed:
		add("dataset", "dataset", "Dataset %q is not usable: %s", d.ID, local.Error)
	default:
		add("dataset", "dataset", "Dataset %q is not downloaded on this machine. Start its download first.", d.ID)
	}

	quantEnabled := false
	if t := p.Quantization.Technique; t != nil {
		tech := findTechnique(schema, *t)
		switch {
		case tech == nil:
			add("quantization", "technique", "Quantization technique %q is not supported.", *t)
		case !slices.Contains(tech.AppliesTo, p.QueryType):
			add("quantization", "technique", "%s quantization does not apply to %s vectors.", tech.Label, p.QueryType)
		case compareVersions(schema.QdrantVersion, tech.MinQdrantVersion) < 0:
			add("quantization", "technique", "%s requires Qdrant %s+.", tech.Label, tech.MinQdrantVersion)
		case !slices.Contains(d.SupportedQuantization, tech.ID):
			add("quantization", "technique", "Dataset %q does not support %s quantization.", d.ID, tech.Label)
		default:
			quantEnabled = true
			opts, e := resolve("quantization", tech.Options, p.Quantization.Overrides)
			errs = append(errs, e...)
			res.Quantization = &contract.Quantization{Technique: tech.ID, Options: opts}
		}
	} else if len(p.Quantization.Overrides) > 0 {
		add("quantization", "technique", "Quantization options were sent without a technique.")
	}

	indexParams := applicable(schema.Index.Params, p.QueryType, quantEnabled)
	var e []contract.FieldError
	res.Index, e = resolve("index", indexParams, p.Index.Overrides)
	errs = append(errs, e...)

	seen := map[string]bool{}
	for _, name := range p.Index.PayloadIndexFields {
		i := slices.IndexFunc(d.PayloadFields, func(f contract.PayloadField) bool { return f.Name == name })
		switch {
		case seen[name]:
			add("index", "payloadFields", "Payload field %q is listed twice.", name)
		case i < 0:
			add("index", "payloadFields", "Payload field %q is not available in dataset %q.", name, d.ID)
		case p.FilterMode == "filtered" && !d.PayloadFields[i].Filterable:
			add("index", "payloadFields", "Payload field %q is not filterable.", name)
		default:
			res.PayloadIndexFields = append(res.PayloadIndexFields, d.PayloadFields[i])
		}
		seen[name] = true
	}
	if p.FilterMode == "filtered" && schema.Index.PayloadIndex.RequiredWhenFiltered && len(p.Index.PayloadIndexFields) == 0 {
		add("index", "payloadFields", "Select at least one payload field to index for filtered runs.")
	}

	queryParams := applicable(schema.Query.Params, p.QueryType, quantEnabled)
	res.Query, e = resolve("review", queryParams, p.Query.Overrides)
	errs = append(errs, e...)

	return res, errs
}

// optionProblem returns why id can't be used: missing when it isn't offered, or the option's own reason when it is
// advertised as unavailable. Empty means the option can run.
func optionProblem(opts []contract.Option, id, missing string) string {
	i := slices.IndexFunc(opts, func(o contract.Option) bool { return o.ID == id })
	switch {
	case i < 0:
		return missing
	case !opts[i].IsAvailable():
		if opts[i].UnavailableReason != "" {
			return opts[i].UnavailableReason
		}
		return fmt.Sprintf("%s is not available on this backend.", opts[i].Label)
	}
	return ""
}

func findTechnique(s contract.Schema, id string) *contract.QuantizationTechnique {
	for i := range s.Quantization.Techniques {
		if s.Quantization.Techniques[i].ID == id {
			return &s.Quantization.Techniques[i]
		}
	}
	return nil
}

func applicable(specs []contract.ParamSpec, queryType string, quantEnabled bool) []contract.ParamSpec {
	var out []contract.ParamSpec
	for _, s := range specs {
		if (len(s.AppliesTo) == 0 || slices.Contains(s.AppliesTo, queryType)) && (!s.RequiresQuantization || quantEnabled) {
			out = append(out, s)
		}
	}
	return out
}

// resolve validates overrides and returns effective values (defaults merged with overrides).
func resolve(step string, specs []contract.ParamSpec, overrides map[string]any) (map[string]any, []contract.FieldError) {
	var errs []contract.FieldError
	eff := make(map[string]any, len(specs))
	for _, s := range specs {
		eff[s.Key] = normalize(s, s.Default)
	}
	for k, v := range overrides {
		i := slices.IndexFunc(specs, func(s contract.ParamSpec) bool { return s.Key == k })
		if i < 0 {
			errs = append(errs, contract.FieldError{Step: step, Field: k, Message: k + " is not supported for this configuration."})
			continue
		}
		if msg := checkParam(specs[i], v); msg != "" {
			errs = append(errs, contract.FieldError{Step: step, Field: k, Message: msg})
			continue
		}
		eff[k] = normalize(specs[i], v)
	}
	slices.SortFunc(errs, func(a, b contract.FieldError) int { return strings.Compare(a.Field, b.Field) })
	return eff, errs
}

func normalize(s contract.ParamSpec, v any) any {
	if s.Type == "integer" {
		if f, ok := v.(float64); ok {
			return int64(f)
		}
	}
	return v
}

func checkParam(s contract.ParamSpec, v any) string {
	switch s.Type {
	case "integer", "number":
		f, ok := v.(float64)
		if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
			return s.Label + " must be a number."
		}
		if s.Type == "integer" && f != math.Trunc(f) {
			return s.Label + " must be a whole number."
		}
		if (s.Min != nil && f < *s.Min) || (s.Max != nil && f > *s.Max) {
			return fmt.Sprintf("%s must be between %s and %s.", s.Label, fmtNum(s.Min), fmtNum(s.Max))
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return s.Label + " must be true or false."
		}
	case "enum":
		str, ok := v.(string)
		if !ok || !slices.ContainsFunc(s.Options, func(o contract.EnumOption) bool { return o.Value == str }) {
			return s.Label + " has an unsupported value."
		}
	default:
		return s.Label + " has an unknown type in the schema."
	}
	return ""
}

func fmtNum(f *float64) string {
	if f == nil {
		return "∞"
	}
	return strconv.FormatFloat(*f, 'f', -1, 64)
}

func compareVersions(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(pa), len(pb)); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x - y
		}
	}
	return 0
}
