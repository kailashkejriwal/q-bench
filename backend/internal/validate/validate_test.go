package validate

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"qbench/internal/contract"
)

func loadSchema(t *testing.T) contract.Schema {
	t.Helper()
	raw, err := os.ReadFile("../../config/schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var s contract.Schema
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

var dataset = contract.CatalogDataset{
	ID: "ints", Version: "1",
	Vectors:             []contract.DatasetVector{{Name: "default", Kind: "dense", Dimensions: 100, Distance: "Cosine"}},
	SupportedQueryTypes: []string{"dense"}, SupportsFiltering: true,
	PayloadFields:         []contract.PayloadField{{Name: "a", Type: "integer", Filterable: true}, {Name: "note", Type: "text"}},
	SupportedQuantization: []string{"scalar"},
}

var ready = contract.LocalStatus{Status: contract.LocalReady}

// payload decodes JSON the way the HTTP handler does, so numbers arrive as float64.
func payload(t *testing.T, s string) contract.RunPayload {
	t.Helper()
	var p contract.RunPayload
	if err := json.Unmarshal([]byte(s), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

const valid = `{"schemaVersion":"1","qdrantVersion":"1.13.4","deployment":{"mode":"standalone"},
 "queryType":"dense","filterMode":"filtered","datasetId":"ints",
 "quantization":{"technique":"scalar","overrides":{"quantile":0.95},"effective":{}},
 "index":{"overrides":{"m":32},"effective":{},"payloadIndexFields":["a"]},
 "query":{"overrides":{"top_k":25},"effective":{}}}`

func TestValidPayloadResolvesDefaults(t *testing.T) {
	d := dataset
	res, errs := Run(loadSchema(t), payload(t, valid), &d, ready)
	if len(errs) > 0 {
		t.Fatalf("unexpected errors: %+v", errs)
	}
	if res.Index["m"] != int64(32) || res.Index["ef_construct"] != int64(100) || res.Index["hnsw_on_disk"] != false {
		t.Errorf("index = %v", res.Index)
	}
	if res.Query["top_k"] != int64(25) || res.Query["hnsw_ef"] != int64(128) || res.Query["quantization_rescore"] != true {
		t.Errorf("query = %v", res.Query)
	}
	if res.Quantization == nil || res.Quantization.Options["quantile"] != 0.95 || res.Quantization.Options["always_ram"] != false {
		t.Errorf("quantization = %+v", res.Quantization)
	}
	if len(res.PayloadIndexFields) != 1 || res.PayloadIndexFields[0].Type != "integer" {
		t.Errorf("payload index fields = %+v", res.PayloadIndexFields)
	}
}

func TestQuantizationParamsDroppedWithoutQuantization(t *testing.T) {
	d := dataset
	p := payload(t, strings.Replace(valid, `"technique":"scalar","overrides":{"quantile":0.95}`, `"technique":null,"overrides":{}`, 1))
	res, errs := Run(loadSchema(t), p, &d, ready)
	if len(errs) > 0 {
		t.Fatalf("unexpected errors: %+v", errs)
	}
	if _, ok := res.Query["quantization_rescore"]; ok || res.Quantization != nil {
		t.Errorf("quantization leaked into resolved config: %+v", res)
	}
}

func TestErrorsMapToUISteps(t *testing.T) {
	cases := []struct {
		name, from, to, step, field string
		local                       *contract.LocalStatus
		noDataset                   bool
	}{
		{name: "cluster disabled", from: `{"mode":"standalone"}`, to: `{"mode":"cluster","shard_number":2,"replication_factor":1}`, step: "deployment", field: "deploymentMode"},
		{name: "topology on standalone", from: `{"mode":"standalone"}`, to: `{"mode":"standalone","shard_number":2}`, step: "deployment", field: "deploymentMode"},
		{name: "sparse unsupported", from: `"queryType":"dense"`, to: `"queryType":"sparse"`, step: "dataset", field: "dataset"},
		{name: "m out of range", from: `"m":32`, to: `"m":2`, step: "index", field: "m"},
		{name: "m not an integer", from: `"m":32`, to: `"m":16.5`, step: "index", field: "m"},
		{name: "unknown override", from: `"m":32`, to: `"bogus":1`, step: "index", field: "bogus"},
		{name: "unsupported technique for dataset", from: `"technique":"scalar","overrides":{"quantile":0.95}`, to: `"technique":"binary","overrides":{}`, step: "quantization", field: "technique"},
		{name: "unknown payload field", from: `["a"]`, to: `["zzz"]`, step: "index", field: "payloadFields"},
		{name: "non-filterable field", from: `["a"]`, to: `["note"]`, step: "index", field: "payloadFields"},
		{name: "top_k out of range", from: `"top_k":25`, to: `"top_k":0`, step: "review", field: "top_k"},
		{name: "schema version", from: `"schemaVersion":"1"`, to: `"schemaVersion":"0"`, step: "review", field: "schemaVersion"},
		{name: "not downloaded", step: "dataset", field: "dataset", local: &contract.LocalStatus{Status: contract.LocalNotDownloaded}},
		{name: "downloading", step: "dataset", field: "dataset", local: &contract.LocalStatus{Status: contract.LocalDownloading}},
		{name: "unknown dataset", step: "dataset", field: "dataset", noDataset: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := valid
			if c.from != "" {
				if !strings.Contains(body, c.from) {
					t.Fatalf("fixture does not contain %q", c.from)
				}
				body = strings.Replace(body, c.from, c.to, 1)
			}
			local := ready
			if c.local != nil {
				local = *c.local
			}
			d := &dataset
			if c.noDataset {
				d = nil
			}
			_, errs := Run(loadSchema(t), payload(t, body), d, local)
			for _, e := range errs {
				if e.Step == c.step && e.Field == c.field {
					return
				}
			}
			t.Fatalf("want error on %s/%s, got %+v", c.step, c.field, errs)
		})
	}
}

func TestUnavailableOptionsUseSchemaReason(t *testing.T) {
	schema := loadSchema(t)
	d := dataset
	for _, c := range []struct{ field, from, to, id string }{
		{"deploymentMode", `{"mode":"standalone"}`, `{"mode":"cluster"}`, "cluster"},
	} {
		var want string
		for _, o := range append(schema.DeploymentModes, schema.QueryTypes...) {
			if o.ID == c.id {
				if o.IsAvailable() || o.UnavailableReason == "" {
					t.Fatalf("schema should advertise %s as unavailable with a reason: %+v", c.id, o)
				}
				want = o.UnavailableReason
			}
		}
		_, errs := Run(schema, payload(t, strings.Replace(valid, c.from, c.to, 1)), &d, ready)
		found := false
		for _, e := range errs {
			found = found || (e.Field == c.field && e.Message == want)
		}
		if !found {
			t.Errorf("%s: want %q, got %+v", c.id, want, errs)
		}
	}
}

func TestFilteredRequiresFilterableDataset(t *testing.T) {
	d := dataset
	d.SupportsFiltering = false
	_, errs := Run(loadSchema(t), payload(t, valid), &d, ready)
	if len(errs) == 0 || errs[0].Step != "dataset" {
		t.Fatalf("errors = %+v", errs)
	}
}
