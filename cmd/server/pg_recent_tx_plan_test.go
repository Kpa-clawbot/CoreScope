package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
)

// pgPlanNode is the part of EXPLAIN (FORMAT JSON) these tests read.
type pgPlanNode struct {
	NodeType      string       `json:"Node Type"`
	RelationName  string       `json:"Relation Name"`
	IndexName     string       `json:"Index Name"`
	ScanDirection string       `json:"Scan Direction"`
	IndexCond     string       `json:"Index Cond"`
	SortKey       []string     `json:"Sort Key"`
	Plans         []pgPlanNode `json:"Plans"`
}

// walk calls visit on n and every node below it.
func (n *pgPlanNode) walk(visit func(*pgPlanNode)) {
	visit(n)
	for i := range n.Plans {
		n.Plans[i].walk(visit)
	}
}

// explainPrepared returns the plan Postgres has for EXECUTE call on conn.
func explainPrepared(t *testing.T, conn *sql.Conn, call string) (pgPlanNode, string) {
	t.Helper()
	var raw string
	if err := conn.QueryRowContext(context.Background(), `EXPLAIN (FORMAT JSON) EXECUTE `+call).Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN EXECUTE %s: %v", call, err)
	}
	var out []struct {
		Plan pgPlanNode `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil || len(out) != 1 {
		t.Fatalf("EXPLAIN output (%v): %s", err, raw)
	}
	return out[0].Plan, raw
}

// recentPlanFaults lists how plan differs from the one
// recentTransmissionsForNodeSQL needs: transmissions read as one backward
// range of idx_transmissions_from_pubkey on from_pubkey, and no sort on the
// transmission id. Anything else reads rows the LIMIT then throws away.
func recentPlanFaults(plan pgPlanNode) []string {
	var faults []string
	scans := 0
	plan.walk(func(n *pgPlanNode) {
		if n.RelationName == "transmissions" {
			scans++
			if n.NodeType != "Index Scan" || n.IndexName != "idx_transmissions_from_pubkey" ||
				n.ScanDirection != "Backward" || !strings.Contains(n.IndexCond, "from_pubkey = $1") {
				faults = append(faults, "transmissions is read by "+n.NodeType+" "+n.ScanDirection+
					" on "+n.IndexName+" with index condition "+n.IndexCond)
			}
		}
		if n.NodeType == "Sort" {
			for _, k := range n.SortKey {
				if strings.HasPrefix(k, "t.id") {
					faults = append(faults, "sorts on "+k)
				}
			}
		}
	})
	if scans != 1 {
		faults = append(faults, "transmissions is not scanned exactly once")
	}
	return faults
}

// TestRecentTransmissionsForNodePlanPG pins the generic plan of the node
// detail page's recent-transmissions query (the plan a pooled connection
// settles on, and the one that cannot see how many packets the node has):
// with id in idx_transmissions_from_pubkey (pgschema migration 0008) it is one
// index range that stops after LIMIT rows. The control at the end puts the
// version 7 index back and requires the same check to fail, so this test
// cannot pass on a schema that reads every packet of the node.
func TestRecentTransmissionsForNodePlanPG(t *testing.T) {
	db, seed := newPostgresTestDB(t)
	ctx := context.Background()

	// 28,000 transmissions, every fourth an advert: half of those from one
	// node, the rest spread over 600 others. Under 30,000 rows ANALYZE reads
	// the whole table, so the statistics are the same on every run.
	for _, q := range []string{
		`INSERT INTO observers (id, name) VALUES ('obs1', 'One')`,
		`INSERT INTO transmissions (raw_hex, hash, first_seen, payload_type, from_pubkey)
			SELECT 'aa', 'h' || g, '2026-01-01T00:00:00Z', CASE WHEN g % 4 = 0 THEN 4 ELSE 5 END,
				CASE WHEN g % 4 <> 0 THEN NULL WHEN g % 8 = 0 THEN 'heavy' ELSE 'n' || (g % 4800) END
			FROM generate_series(1, 28000) g`,
		`INSERT INTO observations (transmission_id, observer_idx, path_json, timestamp)
			SELECT t.id, (SELECT idx FROM observers), '[]', 1700000000 + t.id FROM transmissions t`,
		`ANALYZE transmissions`,
		`ANALYZE observations`,
		`ANALYZE observers`,
	} {
		if _, err := seed.Exec(q); err != nil {
			t.Fatalf("seed: %v\n%s", err, q)
		}
	}

	// The query returns what it should before its plan is judged.
	recent, err := db.GetRecentTransmissionsForNode("heavy", 20)
	if err != nil || len(recent) != 20 {
		t.Fatalf("GetRecentTransmissionsForNode = %d rows, %v; want 20", len(recent), err)
	}
	if first, last := recent[0]["id"], recent[19]["id"]; first != 28000 || last != 27848 {
		t.Fatalf("recent ids run %v..%v, want 28000..27848 (newest first, every eighth)", first, last)
	}

	// PREPARE, the session setting and the DDL of the control share one
	// connection. None of the statements has arguments, so the driver sends
	// them as they are; it has already turned the query's ? into $1 and $2.
	conn, err := seed.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	exec := func(q string) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	exec(`PREPARE recent_plan AS ` + db.recentTransmissionsForNodeSQL())
	exec(`SET plan_cache_mode = force_generic_plan`)

	plan, raw := explainPrepared(t, conn, `recent_plan('heavy', 20)`)
	if faults := recentPlanFaults(plan); len(faults) > 0 {
		t.Errorf("generic plan of the recent-transmissions query: %s\n%s", strings.Join(faults, "; "), raw)
	}

	// Control: the version 7 index (from_pubkey alone) cannot give that plan.
	exec(`BEGIN`)
	exec(`DROP INDEX idx_transmissions_from_pubkey`)
	exec(`CREATE INDEX idx_transmissions_from_pubkey ON transmissions(from_pubkey)`)
	old, raw := explainPrepared(t, conn, `recent_plan('heavy', 20)`)
	exec(`ROLLBACK`)
	if faults := recentPlanFaults(old); len(faults) == 0 {
		t.Errorf("the check passes with the version 7 index too, so it proves nothing:\n%s", raw)
	}
}
