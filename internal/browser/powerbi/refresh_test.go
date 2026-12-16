package powerbi

import "testing"

func TestParseRefreshDetails(t *testing.T) {
	id, kv := parseRefreshDetails([]string{"Refresh details", "Type: Scheduled", "Status: Completed", "Request ID", "58B1C2D3-0000-4000-8000-123456789ABC", "Message: ok"})
	if id != "58b1c2d3-0000-4000-8000-123456789abc" || kv["Type"] != "Scheduled" || kv["Message"] != "ok" {
		t.Errorf("got %q %v", id, kv)
	}
	if id, _ := parseRefreshDetails([]string{"nothing here"}); id != "" {
		t.Errorf("id %q", id)
	}
}

func TestTerminalAndCache(t *testing.T) {
	for s, want := range map[string]bool{"Completed": true, "Failed": true, "In progress": false, "Unknown": false, "": false} {
		if terminalStatus(s) != want {
			t.Errorf("%q", s)
		}
	}
	c := &refreshCache{Runs: map[string]PBIRefreshRun{}, Index: map[string]string{}}
	run := runFromCells([]string{"Type", "Start", "End", "Status"}, []string{"Scheduled", "a", "b", "Completed"})
	run.ID = "x"
	if !c.remember(run) {
		t.Fatal("not remembered")
	}
	got, ok := c.lookup(PBIRefreshRun{Type: "Scheduled", Start: "a", End: "b"})
	if !ok || got.ID != "x" || !got.Cached {
		t.Errorf("lookup %v %v", got, ok)
	}
	run.Status = "In progress"
	if c.remember(run) {
		t.Error("running refresh cached")
	}
}

func TestScheduleParsing(t *testing.T) {
	lines := []string{"Gateway", "Refresh", "Configure a refresh schedule", "On", "Refresh frequency", "Daily", "Time zone", "(UTC) UTC", "Time", "8:00 AM", "Parameters", "x"}
	sec := refreshSection(lines)
	if len(sec) != 9 {
		t.Fatalf("section %v", sec)
	}
	kv := parseSchedule(sec)
	if len(kv) != 4 || kv[1].Value != "Daily" || kv[3].Value != "8:00 AM" {
		t.Errorf("kv %v", kv)
	}
	if a := addedLines([]string{"a", "b"}, []string{"a", "c", "b"}); len(a) != 1 || a[0] != "c" {
		t.Errorf("added %v", a)
	}
}

func TestLineage(t *testing.T) {
	ds := buildLineageNode("NodeContainer4Datasource_tab_51", "datasource", "conn", false,
		[]string{"Snowflake", "lw81223;WH", "Source. Sends data to Onramp Snowflake"})
	if ds.Key != "4Datasource_tab_51" || ds.Type != "Snowflake" || ds.Name != "lw81223;WH" || ds.Role == "" {
		t.Errorf("datasource %+v", ds)
	}
	m := buildLineageNode("NodeContainer4fca98c0", "item", "Onramp Snowflake", true,
		[]string{"Onramp Snowflake", "Semantic model", "Refreshed: 9/9/26, 11:17:23 AM", "Final destination. Receives data from 4 sources: a, b"})
	if m.Type != "Semantic model" || m.Refreshed != "9/9/26, 11:17:23 AM" || m.Role == "" || m.Workspace != "" || !m.Selected {
		t.Errorf("model %+v", m)
	}
	r := buildLineageNode("NodeContainerx", "item", "Regulator Report", false, []string{"Regulator Report", "Report", "Onramp Reporting [Production]"})
	if r.Workspace != "Onramp Reporting [Production]" {
		t.Errorf("report %+v", r)
	}
	l := &PBILineage{Scope: "workspace", Model: "M", Workspace: "W", Nodes: []PBILineageNode{ds, m},
		Edges: []PBILineageEdge{{From: ds.Name, To: m.Name, FromKey: ds.Key, ToKey: m.Key}}}
	lineageOrder(l.Nodes)
	if l.Nodes[0].Kind != "datasource" {
		t.Error("sources first")
	}
	if tx := l.Transcript(); !contains(tx, "to    Onramp Snowflake") || !contains(tx, "from  lw81223;WH") {
		t.Errorf("transcript:\n%s", tx)
	}
}

func contains(s, sub string) bool { return len(s) >= len(sub) && (func() bool { return indexOf(s, sub) >= 0 })() }

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
