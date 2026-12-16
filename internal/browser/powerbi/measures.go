package powerbi

// Measures of the semantic model, and their DAX. The names come from the model read
// (PowerBIModel, cached). The DAX is read in the model's Model view: selecting a measure
// in the Data pane shows "Name = expression" in the formula bar. It is read only (the view
// is in Viewing mode); nothing is changed or saved. DAX read once is cached per model id.

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"edgeai/internal/browser"
)

// PBIMeasure is one measure and the table it lives in.
type PBIMeasure struct {
	Table string `json:"table"`
	Name  string `json:"name"`
	DAX   string `json:"dax,omitempty"`
}

// PBIMeasures is what PowerBIMeasures returns.
type PBIMeasures struct {
	Model    string       `json:"model"`
	ModelID  string       `json:"modelId,omitempty"`
	CachedAt string       `json:"cachedAt,omitempty"` // the model (names) came from the cache
	Total    int          `json:"totalInModel"`       // measures in the whole model, before the filters
	Measures []PBIMeasure `json:"measures"`
	// MeasureTables are the tables that hold measures only (no columns).
	MeasureTables []string `json:"measureTables,omitempty"`
	WithDAX       bool     `json:"withDax,omitempty"`
	Warnings      []string `json:"warnings,omitempty"`
}

// measureEntry is what the cache keeps of one measure.
type measureEntry struct {
	DAX string `json:"dax"`
}

// measureCache is the cached "measures" entry, keyed by table and then by measure name, so two
// tables that hold a measure of the same name do not collide:
//
//	{"measures": {"TABLE": {"NAME": {"dax": ""}}}}
type measureCache struct {
	Measures map[string]map[string]measureEntry `json:"measures"`
}

// UnmarshalJSON also reads the older shape, a list of {table, name, dax}, so a cache written
// before the change is still used (the next write saves it in the new shape).
func (c *measureCache) UnmarshalJSON(b []byte) error {
	var raw struct {
		Measures json.RawMessage `json:"measures"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	c.Measures = map[string]map[string]measureEntry{}
	if len(raw.Measures) == 0 || string(raw.Measures) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw.Measures, &c.Measures); err == nil {
		return nil
	}
	var list []PBIMeasure
	if err := json.Unmarshal(raw.Measures, &list); err != nil {
		return err
	}
	c.Measures = map[string]map[string]measureEntry{}
	for _, x := range list {
		if c.Measures[x.Table] == nil {
			c.Measures[x.Table] = map[string]measureEntry{}
		}
		c.Measures[x.Table][x.Name] = measureEntry{DAX: x.DAX}
	}
	return nil
}

func measureKey(table, name string) string { return table + "\x00" + name }

// Transcript renders the measures grouped by table.
func (m *PBIMeasures) Transcript() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Semantic model: %s", m.Model)
	if m.CachedAt != "" {
		fmt.Fprintf(&sb, "  (names from the cache, read %s: add --refresh to read again)", m.CachedAt)
	}
	fmt.Fprintf(&sb, "\n%d measure(s)", len(m.Measures))
	if len(m.Measures) != m.Total {
		fmt.Fprintf(&sb, " matched, of %d in the model", m.Total)
	}
	sb.WriteString(". Power BI keeps every measure in a home table, so none is outside a table.\n")
	if len(m.MeasureTables) > 0 {
		fmt.Fprintf(&sb, "Tables holding only measures: %s\n", strings.Join(m.MeasureTables, ", "))
	}
	last := ""
	for _, x := range m.Measures {
		if x.Table != last {
			n := 0
			for _, y := range m.Measures {
				if y.Table == x.Table {
					n++
				}
			}
			fmt.Fprintf(&sb, "\n%s (%d)\n", x.Table, n)
			last = x.Table
		}
		if !m.WithDAX {
			fmt.Fprintf(&sb, "  %s\n", x.Name)
			continue
		}
		fmt.Fprintf(&sb, "  %s =\n", x.Name)
		if x.DAX == "" {
			sb.WriteString("      (the DAX could not be read)\n")
			continue
		}
		for _, l := range strings.Split(strings.ReplaceAll(x.DAX, "\r", ""), "\n") {
			fmt.Fprintf(&sb, "      %s\n", l)
		}
	}
	for _, w := range m.Warnings {
		fmt.Fprintf(&sb, "\nNote: %s", w)
	}
	return strings.TrimRight(sb.String(), "\n")
}

func matchWord(have, want string) (exact, part bool) {
	h, w := strings.ToLower(strings.TrimSpace(have)), strings.ToLower(strings.TrimSpace(want))
	return h == w, strings.Contains(h, w)
}

// pickMeasures filters by table and measure name: an exact (case-insensitive) match wins over "contains".
func pickMeasures(all []PBIMeasure, table, name string) []PBIMeasure {
	sel := func(get func(PBIMeasure) string, in []PBIMeasure, want string) []PBIMeasure {
		if strings.TrimSpace(want) == "" {
			return in
		}
		var ex, pt []PBIMeasure
		for _, x := range in {
			e, p := matchWord(get(x), want)
			if e {
				ex = append(ex, x)
			}
			if p {
				pt = append(pt, x)
			}
		}
		if len(ex) > 0 {
			return ex
		}
		return pt
	}
	out := sel(func(x PBIMeasure) string { return x.Table }, all, table)
	return sel(func(x PBIMeasure) string { return x.Name }, out, name)
}

// pbiWithModelTab runs fn on a Model view: the tab itself if it is one, else the one View
// semantic model opens (closed again afterwards).
func (b *Client) pbiWithModelTab(o PBIOpts, fn func(sid string) error) (warns []string, err error) {
	sid, _, st, err := b.pbiTab(o)
	if err != nil {
		return nil, err
	}
	if ModelID(st.URL) == "" {
		msid, mid, w, e := b.pbiOpenModelTab(o, sid)
		warns = append(warns, w...)
		if mid != "" {
			defer func() {
				if _, e := b.CloseTab(mid); e != nil {
					warns = append(warns, "could not close the model tab "+browser.ShortID(mid)+": "+e.Error())
				}
			}()
		}
		if e != nil {
			return warns, e
		}
		sid = msid
	}
	var rd pbiModelReady
	for end := time.Now().Add(60 * time.Second); time.Now().Before(end); b.Tick(sid, 700*time.Millisecond) {
		if err := b.pbiModelCall(sid, "ready()", &rd); err != nil {
			return warns, err
		}
		if rd.OK {
			break
		}
	}
	if !rd.OK {
		return warns, errors.New("the Model view did not load in 60s (check `edgeai screenshot`)")
	}
	b.Tick(sid, time.Second)
	return warns, fn(sid)
}

// PowerBIMeasures lists the measures of the model (all, or of one table, or by name). With
// withDAX it also reads each one's DAX expression.
func (b *Client) PowerBIMeasures(o PBIOpts, table, name string, withDAX bool) (*PBIMeasures, error) {
	m, err := b.PowerBIModel(o)
	if err != nil {
		return nil, err
	}
	res := &PBIMeasures{Model: m.Model, ModelID: m.ModelID, CachedAt: m.CachedAt, WithDAX: withDAX, Measures: []PBIMeasure{}}
	var all []PBIMeasure
	for _, t := range m.Tables {
		if len(t.Measures) > 0 && len(t.Columns) == 0 {
			res.MeasureTables = append(res.MeasureTables, t.Name)
		}
		for _, n := range t.Measures {
			all = append(all, PBIMeasure{Table: t.Name, Name: n})
		}
	}
	res.Total = len(all)
	res.Measures = pickMeasures(all, table, name)
	sort.SliceStable(res.Measures, func(i, j int) bool {
		a, c := res.Measures[i], res.Measures[j]
		if !strings.EqualFold(a.Table, c.Table) {
			return strings.ToLower(a.Table) < strings.ToLower(c.Table)
		}
		return strings.ToLower(a.Name) < strings.ToLower(c.Name)
	})
	if len(res.Measures) == 0 {
		if res.Total == 0 {
			res.Warnings = append(res.Warnings, "the model has no measures")
		} else {
			res.Warnings = append(res.Warnings, fmt.Sprintf("no measure matches table %q name %q (list them with `powerbi measures`)", table, name))
		}
		return res, nil
	}
	if !withDAX {
		return res, nil
	}

	// DAX read before comes from the cache; the rest is read in the Model view.
	known := map[string]string{}
	if res.ModelID != "" && !o.Refresh {
		var c measureCache
		if _, ok := cacheGet("measures", res.ModelID, &c); ok {
			for table, ms := range c.Measures {
				for name, x := range ms {
					known[measureKey(table, name)] = x.DAX
				}
			}
		}
	}
	byTable := map[string][]string{}
	var order []string
	for _, x := range res.Measures {
		if _, ok := known[measureKey(x.Table, x.Name)]; ok {
			continue
		}
		if _, ok := byTable[x.Table]; !ok {
			order = append(order, x.Table)
		}
		byTable[x.Table] = append(byTable[x.Table], x.Name)
	}
	if len(order) > 0 {
		warns, err := b.pbiWithModelTab(o, func(sid string) error {
			end := time.Now().Add(8 * time.Minute)
			for _, tb := range order {
				if time.Now().After(end) {
					res.Warnings = append(res.Warnings, "stopped reading DAX after the time limit; run it again for the rest")
					return nil
				}
				ids := make([]string, 0, len(byTable[tb]))
				for _, n := range byTable[tb] {
					ids = append(ids, "measure_"+n)
				}
				var out struct {
					OK  bool
					DAX map[string]*string
				}
				if err := b.pbiModelCall(sid, "readDax("+browser.JSArg("table_"+tb)+","+browser.JSArg(ids)+")", &out); err != nil {
					return err
				}
				if !out.OK {
					res.Warnings = append(res.Warnings, "table "+tb+" was not found in the Data pane")
					continue
				}
				for _, n := range byTable[tb] {
					if v := out.DAX["measure_"+n]; v != nil {
						known[measureKey(tb, n)] = *v
					} else {
						res.Warnings = append(res.Warnings, "could not read the DAX of '"+tb+"'["+n+"]")
					}
				}
			}
			return nil
		})
		res.Warnings = append(res.Warnings, warns...)
		if err != nil {
			return res, err
		}
		if res.ModelID != "" && len(known) > 0 { // keep what was read, merged with what was cached
			keep := map[string]map[string]measureEntry{}
			for _, t := range m.Tables {
				for _, n := range t.Measures {
					if v, ok := known[measureKey(t.Name, n)]; ok {
						if keep[t.Name] == nil {
							keep[t.Name] = map[string]measureEntry{}
						}
						keep[t.Name][n] = measureEntry{DAX: v}
					}
				}
			}
			if e := cachePut("measures", res.ModelID, m.Model, measureCache{Measures: keep}); e != nil {
				res.Warnings = append(res.Warnings, "could not save the cache: "+e.Error())
			}
		}
	}
	for i := range res.Measures {
		res.Measures[i].DAX = known[measureKey(res.Measures[i].Table, res.Measures[i].Name)]
	}
	return res, nil
}
