package main

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestOpenAPIRelayAirtimeShare(t *testing.T) {
	const path = "/api/analytics/relay-airtime-share"
	spec := fetchSpec(t)
	paths := asMap(t, spec["paths"], "paths")
	op := asMap(t, asMap(t, paths[path], path)["get"], "relay airtime GET")
	summary, _ := op["summary"].(string)
	desc, _ := op["description"].(string)
	tags, _ := op["tags"].([]any)
	if summary == "" || summary == path || strings.TrimSpace(desc) == "" || !slices.Contains(tags, any("analytics")) || op["security"] != nil || spec["security"] != nil {
		t.Error("expected a documented public analytics operation")
	}
	params, _ := op["parameters"].([]any)
	var names []string
	for _, raw := range params {
		p := asMap(t, raw, "parameter")
		name, _ := p["name"].(string)
		names = append(names, name)
		if p["in"] != "query" || p["required"] != false || asMap(t, p["schema"], name)["type"] != "string" {
			t.Errorf("expected optional string query parameter, got %v", p)
		}
		if name == "from" || name == "to" {
			description, _ := p["description"].(string)
			if !strings.Contains(strings.ToLower(description), "fractional seconds are truncated") {
				t.Errorf("%s must document fractional-second truncation, got %q", name, description)
			}
			window := ParseTimeWindow(httptest.NewRequest("GET", path+"?"+name+"=2026-01-01T00:00:00.900Z", nil))
			if !window.Includes("2026-01-01T00:00:00Z") || window.Includes("2026-01-01T00:00:00.500Z") != (name == "from") {
				t.Errorf("%s must be inclusive at the truncated second, got %+v", name, window)
			}
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"from", "to", "window"}) {
		t.Errorf("query parameters = %v, want from, to and window", names)
	}
	if loadKnownGaps(t)[path] {
		t.Error("documented relay airtime route must leave the known-gap list")
	}
	response := asMap(t, asMap(t, op["responses"], "responses")["200"], "200")
	media := asMap(t, asMap(t, response["content"], "content")["application/json"], "JSON")
	if asMap(t, media["schema"], "response schema")["$ref"] != "#/components/schemas/RelayAirtimeShareResponse" {
		t.Fatal("expected a concrete RelayAirtimeShareResponse schema")
	}
	schemas := asMap(t, asMap(t, spec["components"], "components")["schemas"], "schemas")
	report := asMap(t, schemas["RelayAirtimeShareResponse"], "RelayAirtimeShareResponse")
	props := asMap(t, report["properties"], "response properties")
	row := asMap(t, asMap(t, props["rows"], "rows")["items"], "row")
	for _, tc := range []struct {
		schema   map[string]any
		optional string
		fields   map[string]string
	}{
		{report, "preset", map[string]string{"rows": "array", "total_count": "integer", "total_score": "integer", "window": "string", "cached": "boolean", "preset": "object"}},
		{row, "advert_kind", map[string]string{"payload_type": "string", "type": "integer", "count": "integer", "count_pct": "number", "score": "integer", "airtime_pct": "number", "advert_kind": "string"}},
		{asMap(t, props["preset"], "preset"), "", map[string]string{"freq_hz": "number", "bw_khz": "number", "sf": "integer", "cr": "integer", "preamble": "integer", "source": "string"}},
	} {
		fields := asMap(t, tc.schema["properties"], "properties")
		required, _ := tc.schema["required"].([]any)
		if tc.schema["type"] != "object" || tc.schema["nullable"] == true || len(fields) != len(tc.fields) {
			t.Errorf("unexpected object schema: %v", tc.schema)
		}
		for name, kind := range tc.fields {
			field := asMap(t, fields[name], name)
			if field["type"] != kind || field["nullable"] == true || slices.Contains(required, any(name)) != (name != tc.optional) {
				t.Errorf("wrong type, nullability or required status for %s: %v (required %v)", name, field, required)
			}
			if (name == "score" || name == "total_score") && field["format"] != "int64" {
				t.Errorf("%s format = %v, want int64", name, field["format"])
			}
		}
	}

	// Exercise both omissions through the handler, including an empty, non-null rows array.
	get := func(store *PacketStore) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		s := &Server{store: store}
		s.handleAnalyticsRelayAirtimeShare(w, httptest.NewRequest("GET", path, nil))
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	empty := get(nil)
	_, hasPreset := empty["preset"]
	if rows, ok := empty["rows"].([]any); !ok || len(rows) != 0 || hasPreset {
		t.Errorf("expected empty rows and no preset without a store: %v", empty)
	}
	body := get(newRelayAirtimeShareTestStore([]*StoreTx{
		makeRelayAirtimeTx(1, PayloadADVERT, 100, 0, "ad01"),
		makeRelayAirtimeTx(2, PayloadACK, 10, 0, "ac02"),
	}))
	asMap(t, body["preset"], "preset")
	rows, _ := body["rows"].([]any)
	if len(rows) != 2 {
		t.Fatalf("expected an advert and an ACK, got %v", rows)
	}
	for _, raw := range rows {
		r := asMap(t, raw, "row")
		if _, present := r["advert_kind"]; present != (r["type"] == float64(PayloadADVERT)) {
			t.Errorf("advert_kind should appear only on adverts: %v", r)
		}
	}
}
