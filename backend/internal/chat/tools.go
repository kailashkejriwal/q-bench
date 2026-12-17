package chat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"

	"qbench/internal/catalog"
	"qbench/internal/contract"
	"qbench/internal/llm"
	"qbench/internal/validate"
)

// The assistant's only tools. All are read-only except propose_run, which stores a
// validated proposal in the session; nothing here can start a run.
const (
	toolCapabilities = "get_capabilities"
	toolListDatasets = "list_datasets"
	toolGetDataset   = "get_dataset"
	toolProposeRun   = "propose_run"
)

const (
	prefSmallest = "smallest"
	prefLargest  = "largest"
	prefClosest  = "closest_to_target"
)

func obj(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func (m *Manager) optionIDs(opts []contract.Option) []string {
	ids := make([]string, len(opts))
	for i, o := range opts {
		ids[i] = o.ID
	}
	return ids
}

func (m *Manager) quantizationChoices() []string {
	out := []string{"none"}
	for _, t := range m.schema.Quantization.Techniques {
		out = append(out, t.ID)
	}
	return out
}

func (m *Manager) tools() []llm.Tool {
	queryTypes := map[string]any{"type": "string", "enum": m.optionIDs(m.schema.QueryTypes)}
	filterModes := map[string]any{"type": "string", "enum": m.optionIDs(m.schema.FilterModes)}
	quant := map[string]any{"type": "string", "enum": m.quantizationChoices(),
		"description": `"none" for no quantization, otherwise a technique ID.`}
	count := map[string]any{"type": "integer", "minimum": catalog.MinVectors, "maximum": catalog.MaxVectors}
	def := func(name, desc string, params map[string]any) llm.Tool {
		return llm.Tool{Type: "function", Function: llm.ToolFunction{Name: name, Description: desc, Parameters: params}}
	}
	return []llm.Tool{
		def(toolCapabilities,
			"Return what this backend can run: query types, filter modes, deployment modes and quantization techniques, each with availability. Use before telling the user what is supported.",
			obj(map[string]any{})),
		def(toolListDatasets,
			"Search the approved dataset catalog. Every returned field comes from catalog metadata. Datasets are always run in full, so vectorCount is exactly how many vectors a run indexes. targetVectorCount keeps datasets between half and double the target. preference orders results: smallest = fewest vectors then smallest download; largest = most vectors; closest_to_target = nearest vectorCount to targetVectorCount. If nothing matches, the result lists the nearest datasets so you can ask the user instead of guessing.",
			obj(map[string]any{
				"queryType":         queryTypes,
				"filterMode":        filterModes,
				"targetVectorCount": count,
				"minVectorCount":    count,
				"maxVectorCount":    count,
				"quantization":      quant,
				"preference":        map[string]any{"type": "string", "enum": []string{prefSmallest, prefLargest, prefClosest}},
				"limit":             map[string]any{"type": "integer", "minimum": 1, "maximum": 20},
			})),
		def(toolGetDataset,
			"Return catalog details for one dataset, including vectors, payload fields (with filterable flags), supported quantization, and local download status.",
			obj(map[string]any{"datasetId": map[string]any{"type": "string"}}, "datasetId")),
		def(toolProposeRun,
			"Build and validate a complete run configuration with backend defaults, then show it to the user for review. This never starts a run: only the user's explicit confirmation in the UI can. Filtered runs need payloadIndexFields chosen from the dataset's filterable fields. Overrides are optional {parameterKey: value} maps using schema parameter keys; omit them to keep defaults.",
			obj(map[string]any{
				"datasetId":             map[string]any{"type": "string"},
				"queryType":             queryTypes,
				"filterMode":            filterModes,
				"quantization":          quant,
				"payloadIndexFields":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"indexOverrides":        map[string]any{"type": "object"},
				"queryOverrides":        map[string]any{"type": "object"},
				"quantizationOverrides": map[string]any{"type": "object"},
			}, "datasetId", "queryType", "filterMode")),
	}
}

type toolError struct {
	Error       string   `json:"error"`
	Message     string   `json:"message"`
	ValidValues []string `json:"validValues,omitempty"`
}

// dispatch executes one tool call. Failures become tool results the model can recover
// from; they never abort the turn.
func (m *Manager) dispatch(s *Session, tc llm.ToolCall) (any, Activity) {
	name := tc.Function.Name
	act := Activity{Tool: name, Status: "ok"}
	fail := func(code, msg string, valid []string) (any, Activity) {
		act.Status = "error"
		if act.Label == "" {
			act.Label = "Rejected an invalid tool request"
		}
		return toolError{Error: code, Message: msg, ValidValues: valid}, act
	}
	var schema map[string]any
	for _, t := range m.tools() {
		if t.Function.Name == name {
			schema = t.Function.Parameters
		}
	}
	if schema == nil {
		act.Label = "Rejected a request for an unavailable tool"
		names := []string{toolCapabilities, toolListDatasets, toolGetDataset, toolProposeRun}
		return fail("unknown_tool", fmt.Sprintf("Tool %q does not exist.", name), names)
	}
	args, err := checkArgs(schema, tc.Function.Arguments)
	if err != nil {
		return fail("invalid_arguments", err.Error(), nil)
	}
	switch name {
	case toolCapabilities:
		act.Label = "Checked backend capabilities"
		return m.capabilities(), act
	case toolListDatasets:
		var a listArgs
		if err := remarshal(args, &a); err != nil {
			return fail("invalid_arguments", err.Error(), nil)
		}
		res := m.listDatasets(s, a)
		act.Label = fmt.Sprintf("Searched the dataset catalog (%d %s)", len(res.Datasets), plural(len(res.Datasets), "match", "matches"))
		return res, act
	case toolGetDataset:
		id, _ := args["datasetId"].(string)
		d, ok := m.catalog.Get(id)
		if !ok {
			act.Label = "Looked up a dataset that is not in the catalog"
			return fail("not_found", fmt.Sprintf("Dataset %q is not in the approved catalog. Use list_datasets to find valid IDs.", id), nil)
		}
		act.Label = "Looked up dataset " + d.Name
		return m.datasetDetail(d), act
	case toolProposeRun:
		var a proposeArgs
		if err := remarshal(args, &a); err != nil {
			return fail("invalid_arguments", err.Error(), nil)
		}
		res, ok := m.proposeRun(s, a)
		if !ok {
			act.Label = "Checked a configuration that needs changes"
			act.Status = "error"
		} else {
			act.Label = "Validated the configuration"
		}
		return res, act
	}
	return fail("unknown_tool", fmt.Sprintf("Tool %q is not implemented.", name), nil)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// checkArgs parses arguments and validates them against a tool's JSON schema subset
// (object, string, integer, array of strings, enum, minimum/maximum, required, no extras).
func checkArgs(schema map[string]any, raw string) (map[string]any, error) {
	if strings.TrimSpace(raw) == "" {
		raw = "{}"
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.UseNumber()
	var args map[string]any
	if err := dec.Decode(&args); err != nil || dec.More() {
		return nil, fmt.Errorf("arguments must be a single JSON object")
	}
	if args == nil {
		args = map[string]any{}
	}
	props, _ := schema["properties"].(map[string]any)
	required, _ := schema["required"].([]string)
	for _, r := range required {
		if _, ok := args[r]; !ok {
			return nil, fmt.Errorf("missing required argument %q", r)
		}
	}
	for k, v := range args {
		p, ok := props[k].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("unknown argument %q", k)
		}
		if err := checkValue(k, p, v); err != nil {
			return nil, err
		}
	}
	return args, nil
}

func checkValue(k string, p map[string]any, v any) error {
	switch p["type"] {
	case "string":
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("argument %q must be a string", k)
		}
		if enum, ok := p["enum"].([]string); ok && !slices.Contains(enum, s) {
			return fmt.Errorf("argument %q must be one of %s", k, strings.Join(enum, ", "))
		}
	case "integer":
		n, ok := v.(json.Number)
		if !ok {
			return fmt.Errorf("argument %q must be an integer", k)
		}
		f, err := n.Float64()
		if err != nil || f != math.Trunc(f) {
			return fmt.Errorf("argument %q must be an integer", k)
		}
		if lo, ok := toFloat(p["minimum"]); ok && f < lo {
			return fmt.Errorf("argument %q must be at least %v", k, p["minimum"])
		}
		if hi, ok := toFloat(p["maximum"]); ok && f > hi {
			return fmt.Errorf("argument %q must be at most %v", k, p["maximum"])
		}
	case "array":
		arr, ok := v.([]any)
		if !ok {
			return fmt.Errorf("argument %q must be an array", k)
		}
		for _, e := range arr {
			if _, ok := e.(string); !ok {
				return fmt.Errorf("argument %q must be an array of strings", k)
			}
		}
	case "object":
		if _, ok := v.(map[string]any); !ok {
			return fmt.Errorf("argument %q must be an object", k)
		}
	}
	return nil
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}

func remarshal(in map[string]any, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

// ---- get_capabilities ----

type capOption struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Available bool   `json:"available"`
	Reason    string `json:"unavailableReason,omitempty"`
}

func capOptions(opts []contract.Option) []capOption {
	out := make([]capOption, len(opts))
	for i, o := range opts {
		out[i] = capOption{ID: o.ID, Label: o.Label, Available: o.IsAvailable(), Reason: o.UnavailableReason}
	}
	return out
}

func (m *Manager) capabilities() any {
	type tech struct {
		ID        string   `json:"id"`
		Label     string   `json:"label"`
		AppliesTo []string `json:"appliesTo"`
	}
	techs := make([]tech, len(m.schema.Quantization.Techniques))
	for i, t := range m.schema.Quantization.Techniques {
		techs[i] = tech{ID: t.ID, Label: t.Label, AppliesTo: t.AppliesTo}
	}
	return map[string]any{
		"qdrantVersion":      m.schema.QdrantVersion,
		"deploymentModes":    capOptions(m.schema.DeploymentModes),
		"queryTypes":         capOptions(m.schema.QueryTypes),
		"filterModes":        capOptions(m.schema.FilterModes),
		"quantization":       techs,
		"datasetVectorRange": map[string]int64{"min": catalog.MinVectors, "max": catalog.MaxVectors},
		"capacityEstimation": "disabled",
	}
}

// ---- list_datasets / get_dataset ----

type listArgs struct {
	QueryType         string `json:"queryType"`
	FilterMode        string `json:"filterMode"`
	TargetVectorCount int64  `json:"targetVectorCount"`
	MinVectorCount    int64  `json:"minVectorCount"`
	MaxVectorCount    int64  `json:"maxVectorCount"`
	Quantization      string `json:"quantization"`
	Preference        string `json:"preference"`
	Limit             int    `json:"limit"`
}

type datasetSummary struct {
	ID                string                  `json:"id"`
	Name              string                  `json:"name"`
	VectorCount       int64                   `json:"vectorCount"`
	Dimensions        int                     `json:"dimensions,omitempty"`
	Distance          string                  `json:"distance,omitempty"`
	Vectors           []contract.DatasetVector `json:"vectors,omitempty"`
	SupportedQueryTypes []string              `json:"supportedQueryTypes,omitempty"`
	SupportsFiltering bool                    `json:"supportsFiltering"`
	FilterableFields  []string                `json:"filterablePayloadFields,omitempty"`
	Quantization      []string                `json:"supportedQuantization"`
	DownloadSizeBytes int64                   `json:"downloadSizeBytes,omitempty"`
	LocalStatus       string                  `json:"localStatus"`
	SparseProfile     *contract.SparseVectorParams `json:"sparseProfile,omitempty"`
	HybridProfile     *contract.HybridProfile `json:"hybridProfile,omitempty"`
}

type listResult struct {
	Datasets    []datasetSummary `json:"datasets"`
	Recommended string           `json:"recommended,omitempty"`
	Criteria    Criteria         `json:"appliedCriteria"`
	Note        string           `json:"note,omitempty"`
	Nearest     []datasetSummary `json:"nearestOutsideCriteria,omitempty"`
}

func (m *Manager) summary(d contract.CatalogDataset) datasetSummary {
	sum := datasetSummary{ID: d.ID, Name: d.Name, VectorCount: d.VectorCount, SupportsFiltering: d.SupportsFiltering,
		Quantization: d.SupportedQuantization, DownloadSizeBytes: d.Source.SizeBytes, LocalStatus: string(m.store.Status(d).Status),
		Vectors: d.Vectors, SupportedQueryTypes: d.SupportedQueryTypes, SparseProfile: d.SparseProfile, HybridProfile: d.HybridProfile}
	if sum.Quantization == nil {
		sum.Quantization = []string{}
	}
	if len(d.Vectors) > 0 {
		// Preserve legacy Dimensions/Distance for backward compat (first dense vector)
		for _, v := range d.Vectors {
			if v.Kind == "dense" {
				sum.Dimensions, sum.Distance = v.Dimensions, v.Distance
				break
			}
		}
		if sum.Dimensions == 0 && d.Vectors[0].Kind == "sparse" {
			// sparse-only: leave dimensions empty
		}
	}
	for _, f := range d.PayloadFields {
		if f.Filterable {
			sum.FilterableFields = append(sum.FilterableFields, f.Name)
		}
	}
	return sum
}

// listDatasets filters the catalog and records the criteria in the session.
func (m *Manager) listDatasets(s *Session, a listArgs) listResult {
	c := &s.criteria
	merge := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	merge(&c.QueryType, a.QueryType)
	merge(&c.FilterMode, a.FilterMode)
	merge(&c.Quantization, a.Quantization)
	merge(&c.Preference, a.Preference)
	if a.TargetVectorCount > 0 {
		c.TargetVectorCount = a.TargetVectorCount
	}

	lo, hi := a.MinVectorCount, a.MaxVectorCount
	if a.TargetVectorCount > 0 {
		if lo == 0 {
			lo = a.TargetVectorCount / 2
		}
		if hi == 0 {
			hi = a.TargetVectorCount * 2
		}
	}
	all, _ := m.catalog.List()
	var matched, rest []contract.CatalogDataset
	for _, d := range all {
		if c.QueryType != "" && !slices.Contains(d.SupportedQueryTypes, c.QueryType) {
			continue
		}
		if c.FilterMode == "filtered" && !d.SupportsFiltering {
			continue
		}
		if q := c.Quantization; q != "" && q != "none" && !slices.Contains(d.SupportedQuantization, q) {
			continue
		}
		if (lo > 0 && d.VectorCount < lo) || (hi > 0 && d.VectorCount > hi) {
			rest = append(rest, d)
			continue
		}
		matched = append(matched, d)
	}
	target := c.TargetVectorCount
	order := func(ds []contract.CatalogDataset, pref string) {
		sort.SliceStable(ds, func(i, j int) bool {
			a, b := ds[i], ds[j]
			switch pref {
			case prefLargest:
				if a.VectorCount != b.VectorCount {
					return a.VectorCount > b.VectorCount
				}
			case prefClosest:
				da, db := absDiff(a.VectorCount, target), absDiff(b.VectorCount, target)
				if da != db {
					return da < db
				}
			default:
				if a.VectorCount != b.VectorCount {
					return a.VectorCount < b.VectorCount
				}
			}
			if a.Source.SizeBytes != b.Source.SizeBytes {
				return a.Source.SizeBytes < b.Source.SizeBytes
			}
			return a.ID < b.ID
		})
	}
	pref := c.Preference
	if pref == "" && target > 0 {
		pref = prefClosest
	}
	order(matched, pref)
	limit := a.Limit
	if limit == 0 {
		limit = 10
	}
	res := listResult{Datasets: []datasetSummary{}, Criteria: *c}
	for i, d := range matched {
		if i == limit {
			break
		}
		res.Datasets = append(res.Datasets, m.summary(d))
	}
	if len(res.Datasets) > 0 && c.Preference != "" {
		res.Recommended = res.Datasets[0].ID
	}
	if len(res.Datasets) == 0 {
		res.Note = "No catalog dataset matches all criteria. Tell the user and ask which constraint to relax; do not substitute a dataset without asking."
		if target > 0 {
			order(rest, prefClosest)
		}
		for i, d := range rest {
			if i == 3 {
				break
			}
			res.Nearest = append(res.Nearest, m.summary(d))
		}
	}
	return res
}

func absDiff(a, b int64) int64 {
	if a > b {
		return a - b
	}
	return b - a
}

func (m *Manager) datasetDetail(d contract.CatalogDataset) any {
	v := d.View(m.store.Status(d))
	// Include sparse/hybrid profiles for representation provenance per PRD.
	return map[string]any{
		"id": v.ID, "name": v.Name, "description": v.Description, "vectorCount": v.VectorCount,
		"vectors": v.Vectors, "supportedQueryTypes": v.SupportedQueryTypes, "supportsFiltering": v.SupportsFiltering,
		"payloadFields": v.PayloadFields, "supportedQuantization": v.SupportedQuantization,
		"downloadSizeBytes": v.DownloadSizeBytes, "localStatus": v.Local.Status,
		"sparseProfile": d.SparseProfile, "hybridProfile": d.HybridProfile,
	}
}

// ---- propose_run ----

type proposeArgs struct {
	DatasetID             string         `json:"datasetId"`
	QueryType             string         `json:"queryType"`
	FilterMode            string         `json:"filterMode"`
	Quantization          string         `json:"quantization"`
	PayloadIndexFields    []string       `json:"payloadIndexFields"`
	IndexOverrides        map[string]any `json:"indexOverrides"`
	QueryOverrides        map[string]any `json:"queryOverrides"`
	QuantizationOverrides map[string]any `json:"quantizationOverrides"`
}

func orEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// proposeRun builds a payload the same way the manual stepper does (schema defaults plus
// overrides), validates it, and stores it only if the configuration itself is valid. Local
// dataset readiness is reported separately because the user can fix it from the review card.
func (m *Manager) proposeRun(s *Session, a proposeArgs) (any, bool) {
	d, ok := m.catalog.Get(a.DatasetID)
	if !ok {
		return toolError{Error: "not_found", Message: fmt.Sprintf("Dataset %q is not in the approved catalog. Use list_datasets to find valid IDs.", a.DatasetID)}, false
	}
	deployment := ""
	for _, o := range m.schema.DeploymentModes {
		if o.IsAvailable() {
			deployment = o.ID
			break
		}
	}
	p := contract.RunPayload{SchemaVersion: m.schema.SchemaVersion, QdrantVersion: m.schema.QdrantVersion,
		Deployment: contract.Deployment{Mode: deployment}, QueryType: a.QueryType, FilterMode: a.FilterMode, DatasetID: d.ID}
	if a.Quantization != "" && a.Quantization != "none" {
		t := a.Quantization
		p.Quantization.Technique = &t
		p.Quantization.Overrides = orEmpty(a.QuantizationOverrides)
	} else {
		p.Quantization.Overrides = map[string]any{}
	}
	p.Index.Overrides = orEmpty(a.IndexOverrides)
	p.Index.PayloadIndexFields = a.PayloadIndexFields
	if p.Index.PayloadIndexFields == nil {
		p.Index.PayloadIndexFields = []string{}
	}
	p.Query.Overrides = orEmpty(a.QueryOverrides)

	ready := contract.LocalStatus{Status: contract.LocalReady}
	resolved, errs := validate.Run(m.schema, p, &d, ready)
	if len(errs) > 0 {
		res := map[string]any{"status": "invalid", "errors": errs}
		if a.FilterMode == "filtered" {
			res["filterablePayloadFields"] = m.summary(d).FilterableFields
		}
		return res, false
	}
	p.Quantization.Effective = map[string]any{}
	if resolved.Quantization != nil {
		p.Quantization.Effective = resolved.Quantization.Options
	}
	p.Index.Effective = resolved.Index
	p.Query.Effective = resolved.Query

	id := proposalID(p)
	s.proposal = &proposal{id: id, payload: p}
	s.criteria.DatasetID, s.criteria.QueryType, s.criteria.FilterMode = d.ID, a.QueryType, a.FilterMode
	if a.Quantization != "" {
		s.criteria.Quantization = a.Quantization
	}
	local := m.store.Status(d)
	res := map[string]any{
		"status":     "proposed",
		"proposalId": id,
		"resolved":   resolved,
		"dataset":    m.summary(d),
		"note":       "The UI now shows this configuration with a Confirm button. Summarize it briefly and ask the user to review and confirm there. Do not say the run has started.",
	}
	if local.Status != contract.LocalReady {
		res["datasetReady"] = false
		res["note"] = "The configuration is valid, but the dataset is not downloaded on this machine (status: " + string(local.Status) +
			"). The review card lets the user start the download; they can confirm once it is ready. Do not say the run has started."
	}
	return res, true
}

// ---- System prompt ----

func (m *Manager) systemPrompt(s *Session) string {
	var b strings.Builder
	b.WriteString(`You are the Q-Bench assistant. You help the user configure a Qdrant vector-search benchmark.

Rules:
- Facts about datasets, capabilities and parameters come only from tool results. Never invent dataset IDs, vector counts, payload fields, quantization techniques or defaults.
- Call get_capabilities before describing what is supported. If the user asks for something unavailable, say so and offer what is available.
- Use list_datasets to find datasets. Pass the user's constraints as arguments (queryType, filterMode, targetVectorCount, quantization, preference). If no dataset matches, explain and ask which constraint to relax.
- Ask only for information you still need. Do not ask again about anything listed under "Known so far".
- When you have enough information, call propose_run. The user then reviews the full configuration in the UI and confirms it there. You cannot start runs. Never claim a run has started or been queued.
- If propose_run reports errors, fix them (using tool data) or ask the user.
 - Capacity estimation is disabled; do not discuss resource sizing.
 - Reply in concise Markdown. Never show raw JSON or tool payloads to the user.
 - Writing style: professional, concise, and neutral. Do not use emojis or decorative symbols (such as checkmarks, stars, or bullets with icons). Write status as text, for example "Status: Ready locally" and "Recommended". Do not use em dash or en dash punctuation; use a period, comma, colon, parentheses, or ordinary hyphen (-) only where grammatically appropriate. Use short headings and plain bullet lists. Avoid stacking icons, badges, or heavy visual markup. Technical values such as model names, dataset IDs, field names, and numeric values must be reproduced exactly.
`)
	known, _ := json.Marshal(s.criteria)
	if string(known) != "{}" {
		b.WriteString("\nKnown so far (from earlier turns): ")
		b.Write(known)
		b.WriteString("\n")
	}
	if s.proposal != nil {
		fmt.Fprintf(&b, "\nA proposal (%s, dataset %s) is currently shown to the user for confirmation. Call propose_run again if they ask for changes.\n", s.proposal.id, s.proposal.payload.DatasetID)
	}
	return b.String()
}
