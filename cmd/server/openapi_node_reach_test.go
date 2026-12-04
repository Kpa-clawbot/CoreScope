package main

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestOpenAPINodeReach(t *testing.T) {
	const path = "/api/nodes/{pubkey}/reach"
	spec := fetchSpec(t)
	paths := asMap(t, spec["paths"], "paths")
	op := asMap(t, asMap(t, paths[path], path)["get"], "reach operation")
	responses := asMap(t, op["responses"], "responses")
	content := asMap(t, asMap(t, responses["200"], "success")["content"], "content")
	media := asMap(t, content["application/json"], "JSON")
	if asMap(t, media["schema"], "reach schema")["$ref"] != "#/components/schemas/NodeReachResponse" {
		t.Fatal("GET reach must document its concrete response")
	}

	params, _ := op["parameters"].([]any)
	if len(params) != 2 {
		t.Fatalf("reach parameters: %v", params)
	}
	found := map[string]bool{}
	for _, param := range params {
		p := asMap(t, param, "parameter")
		name, _ := p["name"].(string)
		found[name] = true
		kind := asMap(t, p["schema"], name)["type"]
		switch name {
		case "pubkey":
			if p["in"] != "path" || p["required"] != true || kind != "string" {
				t.Errorf("pubkey: %v", p)
			}
		case "days":
			if p["in"] != "query" || p["required"] != false || kind != "integer" {
				t.Errorf("days: %v", p)
			}
			text, _ := p["description"].(string)
			for _, term := range []string{"7", "1", "30", "clamp"} {
				if !strings.Contains(text, term) {
					t.Errorf("days missing %q: %s", term, text)
				}
			}
		}
	}
	if !found["days"] || !found["pubkey"] {
		t.Errorf("reach parameters: %v", params)
	}
	desc, _ := op["description"].(string)
	for _, term := range []string{"64", "400", "404", "429", "Retry-After", "500"} {
		if !strings.Contains(desc, term) {
			t.Errorf("reach description missing %q", term)
		}
	}
	components := asMap(t, asMap(t, spec["components"], "components")["schemas"], "schemas")
	checkReachSchema(t, asMap(t, components["NodeReachResponse"], "NodeReachResponse"), reflect.TypeOf(NodeReachResponse{}), "report")
	if loadKnownGaps(t)[path] {
		t.Error("served Reach schema still listed as a gap")
	}
}

// Compare the served schema against the handler's JSON tags, including nullable
// coordinates and SNR, omitted scopes, and array item shapes.
func checkReachSchema(t *testing.T, schema map[string]any, typ reflect.Type, path string) {
	t.Helper()
	nullable := typ.Kind() == reflect.Pointer
	if (schema["nullable"] == true) != nullable {
		t.Errorf("%s: wrong nullability", path)
	}
	if nullable {
		typ = typ.Elem()
	}
	kinds := map[reflect.Kind]string{reflect.Struct: "object", reflect.Slice: "array", reflect.String: "string", reflect.Int: "integer", reflect.Float64: "number", reflect.Bool: "boolean"}
	if schema["type"] != kinds[typ.Kind()] {
		t.Fatalf("%s: expected %s for %v, got %v", path, kinds[typ.Kind()], typ, schema)
	}
	switch typ.Kind() {
	case reflect.Slice:
		checkReachSchema(t, asMap(t, schema["items"], path+"[]"), typ.Elem(), path+"[]")
	case reflect.Struct:
		props := asMap(t, schema["properties"], path)
		required, _ := schema["required"].([]any)
		if len(props) != typ.NumField() {
			t.Errorf("%s: %d fields in schema, %d on wire", path, len(props), typ.NumField())
		}
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			key, option, _ := strings.Cut(field.Tag.Get("json"), ",")
			if slices.Contains(required, any(key)) != (option != "omitempty") {
				t.Errorf("%s.%s: required list disagrees with JSON tag", path, key)
			}
			checkReachSchema(t, asMap(t, props[key], key), field.Type, path+"."+key)
		}
	}
}
