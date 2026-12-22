package main

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestOpenAPIDroppedPackets(t *testing.T) {
	const path = "/api/dropped-packets"
	spec := fetchSpec(t)
	paths := asMap(t, spec["paths"], "paths")
	op := asMap(t, asMap(t, paths[path], path)["get"], "GET "+path)
	security, _ := op["security"].([]any)
	for _, scheme := range []string{"ApiKeyAuth", "CookieAuth"} {
		if len(security) != 2 || !slices.ContainsFunc(security, func(v any) bool {
			return reflect.DeepEqual(v, map[string]any{scheme: []any{}})
		}) {
			t.Fatalf("GET %s must accept API key or admin session, got security %v", path, security)
		}
	}

	want := map[string]string{"limit": "integer", "observer": "string", "pubkey": "string"}
	params, _ := op["parameters"].([]any)
	for _, raw := range params {
		p := asMap(t, raw, "parameter")
		name, _ := p["name"].(string)
		desc, _ := p["description"].(string)
		if want[name] == "" || p["in"] != "query" || p["required"] != false || desc == "" || asMap(t, p["schema"], name)["type"] != want[name] {
			t.Errorf("unexpected dropped packets parameter %v", p)
		}
		if name == "limit" {
			for _, term := range []string{"use 100.", "listLimits.packetsMax", "exceeds 500,", "resets to 100."} {
				if !strings.Contains(desc, term) {
					t.Errorf("limit description missing %q, got %q", term, desc)
				}
			}
		}
		delete(want, name)
	}
	if len(want) != 0 {
		t.Errorf("missing query parameters %v", want)
	}

	response := asMap(t, asMap(t, op["responses"], "responses")["200"], "200")
	media := asMap(t, asMap(t, response["content"], "content")["application/json"], "JSON")
	if asMap(t, media["schema"], "response schema")["$ref"] != "#/components/schemas/DroppedPacketsResponse" {
		t.Fatalf("GET %s must document its array response, got %v", path, media["schema"])
	}
	schemas := asMap(t, asMap(t, spec["components"], "components")["schemas"], "schemas")
	drops := asMap(t, schemas["DroppedPacketsResponse"], "DroppedPacketsResponse")
	if drops["maxItems"] != float64(500) {
		t.Errorf("expected at most 500 dropped packets, got maxItems %v", drops["maxItems"])
	}
	// GetDroppedPackets emits nullable keys even for SQL NULL, except for raw_hex.
	type drop struct {
		ID           int     `json:"id"`
		Hash         *string `json:"hash"`
		RawHex       string  `json:"raw_hex,omitempty"`
		Reason       *string `json:"reason"`
		ObserverID   *string `json:"observer_id"`
		ObserverName *string `json:"observer_name"`
		NodePubkey   *string `json:"node_pubkey"`
		NodeName     *string `json:"node_name"`
		DroppedAt    *string `json:"dropped_at"`
	}
	checkReachSchema(t, drops, reflect.TypeOf([]drop{}), path)
	item := asMap(t, drops["items"], "dropped packet item")
	stamp := asMap(t, asMap(t, item["properties"], "dropped packet properties")["dropped_at"], "dropped_at")
	if stamp["format"] != "date-time" {
		t.Errorf("expected date-time format for dropped_at, got %v", stamp)
	}
}
