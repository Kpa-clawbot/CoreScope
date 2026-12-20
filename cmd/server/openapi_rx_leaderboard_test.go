package main

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestOpenAPIRxLeaderboard(t *testing.T) {
	const path = "/api/rx-leaderboard"
	spec := fetchSpec(t)
	paths := asMap(t, spec["paths"], "paths")
	op := asMap(t, asMap(t, paths[path], path)["get"], "leaderboard GET")
	response := asMap(t, asMap(t, op["responses"], "responses")["200"], "200")
	media := asMap(t, asMap(t, response["content"], "content")["application/json"], "JSON")
	schema := asMap(t, media["schema"], "leaderboard schema")
	if schema["$ref"] != "#/components/schemas/RxLeaderboardResponse" {
		t.Fatalf("GET %s must document its leaderboard response, got %v", path, schema)
	}
	schemas := asMap(t, asMap(t, spec["components"], "components")["schemas"], "schemas")
	// Check required fields, types and nullability recursively against the wire structs.
	leaderboard := asMap(t, schemas["RxLeaderboardResponse"], "RxLeaderboardResponse")
	checkReachSchema(t, leaderboard, reflect.TypeOf(RxLeaderboardResp{}), "leaderboard")
	props := asMap(t, leaderboard["properties"], "leaderboard properties")
	observers := asMap(t, props["observers"], "observers")
	if got := observers["maxItems"]; got != float64(100) {
		t.Errorf("observers.maxItems = %v, want 100", got)
	}
	item := asMap(t, observers["items"], "observer")
	fields := asMap(t, item["properties"], "observer properties")
	if got := asMap(t, fields["score"], "score")["format"]; got != "double" {
		t.Errorf("observer score format = %v, want double", got)
	}

	if !reflect.DeepEqual(op["tags"], []any{"coverage"}) || op["security"] != nil || spec["security"] != nil {
		t.Errorf("expected a public coverage operation, got %v", op)
	}
	desc, _ := op["description"].(string)
	for _, term := range []string{
		"at most the 500,000 most recent receptions", "results can be partial",
		"Errors use text/plain", "404 when clientRxCoverage is disabled",
		"503 when the database is unavailable", "500 when the query fails",
	} {
		if !strings.Contains(desc, term) {
			t.Errorf("leaderboard description missing %q", term)
		}
	}
	want := map[string][]string{
		"days":  {"clamped to 1–30.", "Missing or non-integer values use 7."},
		"limit": {"(1–100)", "Missing, non-integer or out-of-range values use 20."},
	}
	params, _ := op["parameters"].([]any)
	for _, raw := range params {
		p := asMap(t, raw, "parameter")
		name, _ := p["name"].(string)
		if want[name] == nil || p["in"] != "query" || p["required"] != false || asMap(t, p["schema"], name)["type"] != "integer" {
			t.Errorf("unexpected leaderboard parameter: %v", p)
		}
		description, _ := p["description"].(string)
		for _, phrase := range want[name] {
			if !strings.Contains(description, phrase) {
				t.Errorf("%s description missing %q, got %q", name, phrase, description)
			}
		}
		delete(want, name)
	}
	if len(want) != 0 {
		t.Errorf("missing leaderboard parameters: %v", want)
	}
}

func TestRxLeaderboardDocumentedResponses(t *testing.T) {
	const path = "/api/rx-leaderboard"
	db := seedCoverageDB(t)
	defer db.Close()
	cfg := &Config{}
	router := setupTestRouter(NewServer(db, cfg, NewHub()))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("coverage disabled: got %d, want 404", w.Code)
	}
	cfg.ClientRxCoverage = &ClientRxCoverageConfig{Enabled: true}
	var empty, populated map[string]any
	getJSON(t, router, path, &empty)
	if !reflect.DeepEqual(empty, map[string]any{"days": 7.0, "observers": []any{}}) {
		t.Errorf("expected an empty seven-day leaderboard, got %v", empty)
	}

	// Two observers share a cell. Limiting the output must preserve the fractional score.
	now := time.Now().UTC().Format(time.RFC3339)
	insRx(t, db, "compa", "aabbcc", now, 51.05, 3.72)
	insRx(t, db, "compb", "aabbcc", now, 51.05, 3.72)
	getJSON(t, router, path+"?days=31&limit=1", &populated)
	want := map[string]any{"days": 30.0, "observers": []any{map[string]any{
		"pubkey": "compa", "name": "", "receptions": 1.0, "nodes": 0.0, "cells": 1.0, "score": 0.5,
	}}}
	if !reflect.DeepEqual(populated, want) {
		t.Errorf("leaderboard = %v, want %v", populated, want)
	}
}
