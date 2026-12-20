package main

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

// TestOpenAPINodeRxCoverage distinguishes the per-node request from the global coverage filters.
func TestOpenAPINodeRxCoverage(t *testing.T) {
	const path = "/api/nodes/{pubkey}/rx-coverage"
	spec := fetchSpec(t)
	paths := asMap(t, spec["paths"], "paths")
	op := asMap(t, asMap(t, paths[path], path)["get"], "node RX coverage GET")
	if summary, _ := op["summary"].(string); summary == "" || summary == path || loadKnownGaps(t)[path] {
		t.Errorf("GET %s still lacks a summary or is listed as a known gap", path)
	}
	if !reflect.DeepEqual(op["tags"], []any{"coverage"}) || op["security"] != nil || spec["security"] != nil {
		t.Errorf("GET %s tags = %v, security = %v, want public coverage", path, op["tags"], op["security"])
	}
	checkTerms := func(label string, raw any, terms ...string) {
		t.Helper()
		desc, _ := raw.(string)
		var missing []string
		for _, term := range terms {
			if !strings.Contains(strings.ToLower(desc), strings.ToLower(term)) {
				missing = append(missing, term)
			}
		}
		if len(missing) != 0 {
			t.Errorf("%s description %q omits %q", label, desc, missing)
		}
	}
	checkTerms(path, op["description"], "64", "hex", "bbox", "node-wide", "clientRxCoverage", "hidden", "blacklist",
		"text/plain", "HTTP 400", "HTTP 404", "HTTP 500", "HTTP 503")
	want := map[string]struct {
		in, kind string
		required bool
		terms    []string
	}{
		"pubkey": {in: "path", kind: "string", required: true},
		"bbox":   {in: "query", kind: "string", required: true, terms: []string{"minLat,minLon,maxLat,maxLon"}},
		"days":   {in: "query", kind: "integer", terms: []string{"positive", "30 days", "all", "missing", "non-integer"}},
		"z":      {in: "query", kind: "integer", terms: []string{"zoom", "clamp", "3 to 18", "missing", "privacy"}},
	}
	params, _ := op["parameters"].([]any)
	for _, raw := range params {
		p := asMap(t, raw, "parameter")
		name, _ := p["name"].(string)
		param, ok := want[name]
		if !ok || p["in"] != param.in || p["required"] != param.required || asMap(t, p["schema"], name)["type"] != param.kind {
			t.Errorf("unexpected parameter for GET %s: %v", path, p)
		}
		checkTerms(name, p["description"], param.terms...)
		delete(want, name)
	}
	if len(want) != 0 {
		t.Errorf("GET %s missing parameters %v", path, want)
	}

	response := asMap(t, asMap(t, op["responses"], "responses")["200"], "200")
	media := asMap(t, asMap(t, response["content"], "content")["application/json"], "JSON")
	ref, _ := asMap(t, media["schema"], "response schema")["$ref"].(string)
	name, ok := strings.CutPrefix(ref, "#/components/schemas/")
	if !ok {
		t.Fatalf("GET %s schema reference = %q, want a concrete coverage component", path, ref)
	}
	schemas := asMap(t, asMap(t, spec["components"], "components")["schemas"], "schemas")
	checkNodeRxCoverageSchema(t, asMap(t, schemas[name], name))
}

func checkNodeRxCoverageSchema(t *testing.T, schema map[string]any) {
	t.Helper()
	geoFields := func(raw any, kind string, required ...string) map[string]any {
		t.Helper()
		obj := asMap(t, raw, kind)
		props := asMap(t, obj["properties"], kind+" properties")
		got, _ := obj["required"].([]any)
		if obj["type"] != "object" || obj["nullable"] == true || len(got) != len(required) {
			t.Errorf("%s type = %v, required = %v, want a non-null object requiring %v", kind, obj["type"], got, required)
		}
		for _, key := range required {
			if !slices.Contains(got, any(key)) || asMap(t, props[key], key)["nullable"] == true {
				t.Errorf("%s.%s must be required and non-null", kind, key)
			}
		}
		typ := asMap(t, props["type"], "type")
		if typ["type"] != "string" || !reflect.DeepEqual(typ["enum"], []any{kind}) {
			t.Errorf("%s.type = %v, want only %q", kind, typ, kind)
		}
		return props
	}
	fields := geoFields(schema, "FeatureCollection", "type", "features")
	// The shared Go collection also has gaps and gaps_truncated, exclusive to the global route.
	if len(fields) != 5 {
		t.Errorf("node coverage has %d fields, want 5 without global gap fields", len(fields))
	}
	for key, kind := range map[string]string{"truncated": "boolean", "mobile_receptions": "integer", "mobile_clients": "integer"} {
		field := asMap(t, fields[key], key)
		if field["type"] != kind || field["nullable"] == true {
			t.Errorf("%s = %v, want optional non-null %s", key, field, kind)
		}
	}
	features := asMap(t, fields["features"], "features")
	if features["type"] != "array" || features["maxItems"] != float64(coverageFeatureCap) {
		t.Errorf("features must be an array capped at %d", coverageFeatureCap)
	}
	feature := geoFields(features["items"], "Feature", "type", "geometry", "properties")
	geometry := geoFields(feature["geometry"], "Polygon", "type", "coordinates")
	coords := asMap(t, geometry["coordinates"], "coordinates")
	ring := asMap(t, coords["items"], "ring")
	pair := asMap(t, ring["items"], "pair")
	if coords["type"] != "array" || ring["type"] != "array" || pair["type"] != "array" ||
		pair["minItems"] != 2.0 || pair["maxItems"] != 2.0 || asMap(t, pair["items"], "coordinate")["type"] != "number" {
		t.Errorf("polygon coordinates = %v, want rings of numeric pairs", coords)
	}
	props := asMap(t, feature["properties"], "cell")
	checkReachSchema(t, props, reflect.TypeOf(CoverageProperties{}), "cell")
	nodes := asMap(t, asMap(t, props["properties"], "cell properties")["nodes"], "nodes")
	if got := nodes["maxItems"]; got != float64(coverageCellNodeCap) {
		t.Errorf("nodes.maxItems = %v, want %d", got, coverageCellNodeCap)
	}
}
