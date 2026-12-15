package main

import (
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/meshcore-analyzer/packetpath"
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

// At pathTrust 1 a unique one-byte token is evidence in the wire report, not
// just a descriptive prefix. When another repeater shares it, that evidence drops.
func TestNodeReachDocumentedTokens(t *testing.T) {
	db, pk := newReachIntegrationDB(t, `["AA","01"]`)
	defer db.Close()
	cfg := &Config{PathTrust: &PathTrustConfig{MinHashBytesForMapping: 1}}
	read := func() NodeReachResponse {
		t.Helper()
		server := NewServer(db, cfg, NewHub())
		server.store = newTestStoreWithDB(t, db, cfg)
		rr := serveReach(server, "/api/nodes/"+pk+"/reach")
		var report NodeReachResponse
		if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &report) != nil {
			t.Fatalf("reach status=%d body=%s", rr.Code, rr.Body.String())
		}
		return report
	}
	unique := read()
	if !slices.Equal(unique.ReliableTokens, []string{"01", "01FA", "01FA00"}) || unique.Importance.RelayObservations != 1 {
		t.Fatalf("unique target: tokens=%v relay observations=%d", unique.ReliableTokens, unique.Importance.RelayObservations)
	}
	if !slices.ContainsFunc(unique.Links, func(link NodeReachLink) bool { return link.Pubkey == pk64("aabb") && link.WeHear == 1 }) {
		t.Fatalf("unique one-byte link missing: %#v", unique.Links)
	}
	mustExec(t, db, `INSERT INTO nodes(public_key,name,role) VALUES(?,'Collision','repeater')`, pk64("01bb"))
	colliding := read()
	if slices.Contains(colliding.ReliableTokens, "01") || colliding.Importance.RelayObservations != 0 || len(colliding.Links) != 0 {
		t.Fatalf("ambiguous one-byte evidence: %#v", colliding)
	}

	spec := fetchSpec(t)
	components := asMap(t, asMap(t, spec["components"], "components")["schemas"], "schemas")
	props := asMap(t, asMap(t, components["NodeReachResponse"], "NodeReachResponse")["properties"], "properties")
	item := asMap(t, asMap(t, props["reliable_tokens"], "reliable_tokens")["items"], "token")
	pattern, _ := item["pattern"].(string)
	if pattern == "" {
		t.Fatal("token items must document the supported uppercase hex widths")
	}
	allowed := regexp.MustCompile(pattern)
	for _, token := range unique.ReliableTokens {
		if !allowed.MatchString(token) {
			t.Errorf("schema excludes observed token %q", token)
		}
	}
	for _, token := range []string{"", "f", "01f", "zz", "01FA0000"} {
		if allowed.MatchString(token) {
			t.Errorf("schema accepts invalid token %q", token)
		}
	}
}

// The report says which prefix lengths counted, so the page does not claim
// 1-byte hops when pathTrust leaves them out.
func TestNodeReachReportsMinPrefixBytes(t *testing.T) {
	for _, c := range []struct {
		trust      *PathTrustConfig
		want       int
		wantTokens []string
	}{
		{nil, packetpath.DefaultMinHashBytesForMapping, []string{"01FA", "01FA00"}},
		{&PathTrustConfig{MinHashBytesForMapping: 1}, 1, []string{"01", "01FA", "01FA00"}},
		{&PathTrustConfig{MinHashBytesForMapping: 3}, 3, []string{"01FA00"}},
	} {
		db, pk := newReachIntegrationDB(t, `["AABB","01FA"]`)
		cfg := &Config{PathTrust: c.trust}
		server := NewServer(db, cfg, NewHub())
		server.store = newTestStoreWithDB(t, db, cfg)
		rr := serveReach(server, "/api/nodes/"+pk+"/reach")
		var report NodeReachResponse
		if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &report) != nil {
			t.Fatalf("reach status=%d body=%s", rr.Code, rr.Body.String())
		}
		if report.MinPrefixBytes != c.want {
			t.Errorf("trust %+v: min_prefix_bytes=%d, want %d", c.trust, report.MinPrefixBytes, c.want)
		}
		if !slices.Equal(report.ReliableTokens, c.wantTokens) {
			t.Errorf("trust %+v: tokens=%v, want %v", c.trust, report.ReliableTokens, c.wantTokens)
		}
		db.Close()
	}
	if got := reachMinPrefixBytes(nil); got != packetpath.DefaultMinHashBytesForMapping {
		t.Errorf("nil prefix map: got %d, want the default", got)
	}
}
