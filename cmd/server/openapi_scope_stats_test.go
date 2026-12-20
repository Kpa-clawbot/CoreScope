package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestOpenAPIScopeStatsDocumentation(t *testing.T) {
	const path = "/api/scope-stats"
	spec := fetchSpec(t)
	route := asMap(t, asMap(t, spec["paths"], "paths")[path], path)
	op := asMap(t, route["get"], "scope stats GET")
	if summary, _ := op["summary"].(string); len(route) != 1 || summary == "" || summary == path {
		t.Errorf("expected a documented GET operation, got %v", route)
	}
	if spec["security"] != nil || op["security"] != nil || !reflect.DeepEqual(op["tags"], []any{"analytics"}) {
		t.Errorf("expected a public analytics operation, got %v", op)
	}
	if loadKnownGaps(t)[path] {
		t.Error("documented scope stats must leave the known-gap list")
	}

	params, _ := op["parameters"].([]any)
	if len(params) != 1 {
		t.Fatalf("expected only the window query parameter, got %v", params)
	}
	param := asMap(t, params[0], "window parameter")
	if param["allowEmptyValue"] != true {
		t.Errorf("window must allow an empty value to select the default, got %v", param)
	}
	window := asMap(t, param["schema"], "window schema")
	windows := []any{"1h", "24h", "7d"}
	if param["name"] != "window" || param["in"] != "query" || param["required"] != false ||
		window["type"] != "string" || window["default"] != "24h" || !reflect.DeepEqual(window["enum"], windows) {
		t.Errorf("unexpected window parameter: %v", param)
	}

	responses := asMap(t, op["responses"], "responses")
	jsonSchema := func(status string) map[string]any {
		t.Helper()
		response := asMap(t, responses[status], status)
		content := asMap(t, response["content"], status+" content")
		media := asMap(t, content["application/json"], status+" JSON")
		return asMap(t, media["schema"], status+" schema")
	}
	for status, message := range map[string]string{"400": "window must be 1h, 24h, or 7d", "500": "internal error"} {
		schema := jsonSchema(status)
		field := asMap(t, asMap(t, schema["properties"], status+" properties")["error"], "error")
		if schema["type"] != "object" || !reflect.DeepEqual(schema["required"], []any{"error"}) ||
			field["type"] != "string" || !reflect.DeepEqual(field["enum"], []any{message}) {
			t.Errorf("unexpected %s error response: %v", status, schema)
		}
	}
	if jsonSchema("200")["$ref"] != "#/components/schemas/ScopeStatsResponse" {
		t.Fatal("scope stats must reference its concrete response schema")
	}
	components := asMap(t, asMap(t, spec["components"], "components")["schemas"], "schemas")
	schema := asMap(t, components["ScopeStatsResponse"], "ScopeStatsResponse")
	checkReachSchema(t, schema, reflect.TypeOf(ScopeStatsResponse{}), "scope stats")
	props := asMap(t, schema["properties"], "scope stats properties")
	if !reflect.DeepEqual(asMap(t, props["window"], "window")["enum"], windows) {
		t.Error("response window must echo a supported query window")
	}
	series := asMap(t, props["timeSeries"], "timeSeries")
	item := asMap(t, series["items"], "timeSeries item")
	stamp := asMap(t, asMap(t, item["properties"], "timeSeries properties")["t"], "t")
	if stamp["format"] != "date-time" {
		t.Errorf("expected a date-time bucket timestamp, got %v", stamp)
	}
	desc, _ := series["description"].(string)
	for _, unit := range []string{"UTC", "5-minute", "1-hour", "6-hour"} {
		if !strings.Contains(desc, unit) {
			t.Errorf("timeSeries must explain %q: %q", unit, desc)
		}
	}
}
