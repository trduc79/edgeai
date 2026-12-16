package powerbi

import (
	"fmt"
	"sort"
	"time"
)

// Power BI renders only the rows and columns of a table or matrix that are in view.
// pbiExpandTables wheels the pointer over each such visual, top to bottom and left to
// right, reads the cells at every position and merges them into one grid.

const (
	pbiMaxReads   = 300 // reads per visual
	pbiWheelWait  = 350 * time.Millisecond
	pbiClusterGap = 3 // px: cells whose positions differ by less are in the same row or column
)

type pbiCell struct {
	X, Y int
	Hdr  bool
	T    string
}

type pbiScrollPos struct{ Top, Max, View int }

type pbiCellRead struct {
	OK     bool
	Cells  []pbiCell
	SY, SX pbiScrollPos
	CX, CY int
	K      float64 // the page's scale of the visual (wheel pixels per scroll pixel)
}

func (b *Client) pbiReadCells(sid string, vi int) (r pbiCellRead, err error) {
	err = b.pbiCall(sid, fmt.Sprintf("tCells(%d)", vi), &r)
	return
}

// pbiWheel wheels dx, dy CSS pixels with the pointer at x, y, then waits for the render.
func (b *Client) pbiWheel(sid string, x, y, dx, dy int) error {
	err := b.Call(sid, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseWheel", "x": x, "y": y, "deltaX": dx, "deltaY": dy,
	}, nil)
	b.Tick(sid, pbiWheelWait)
	return err
}

// pbiExpandTables replaces the rendered-only rows and columns of every scrolling table
// of the page by the whole table, and says in Warnings what could not be read.
func (b *Client) pbiExpandTables(sid string, p *PBIPage) {
	var notes []string
	for i := range p.Visuals {
		v := &p.Visuals[i]
		if v.VI == nil || !(v.More || v.MoreX) {
			v.VI = nil
			continue
		}
		name := v.Type
		if v.Title != "" {
			name = v.Title
		}
		cols, rows, complete, err := b.pbiScrollTable(sid, *v.VI)
		v.VI = nil
		switch {
		case err != nil:
			notes = append(notes, fmt.Sprintf("%s scrolls but could not be scrolled (%v); only the cells Power BI has rendered are included", name, err))
		case len(rows) == 0 && len(cols) == 0:
			notes = append(notes, name+" scrolls but no cells could be read while scrolling; only the cells Power BI has rendered are included")
		default:
			v.Columns, v.Rows = cols, rows
			if complete {
				v.More, v.MoreX = false, false
			} else {
				notes = append(notes, name+" is long: scrolling stopped after the read limit, so later rows or columns may be missing")
			}
		}
	}
	p.Warnings = append(p.Warnings, notes...)
}

// pbiScrollTable scrolls visual vi through its whole extent and returns the merged
// columns (header row) and rows. complete is false when the read limit cut it short.
func (b *Client) pbiScrollTable(sid string, vi int) (cols []string, rows [][]string, complete bool, err error) {
	r, err := b.pbiReadCells(sid, vi)
	if err != nil || !r.OK {
		return nil, nil, false, err
	}
	// Back to the top left, where the first read starts.
	for try := 0; try < 6 && (r.SY.Top > 0 || r.SX.Top > 0); try++ {
		if r, err = b.pbiHLeft(sid, vi, r); err != nil {
			return
		}
		if r.SY.Top > 0 {
			if err = b.pbiWheel(sid, r.CX, r.CY, 0, -wheelPx(r.SY.Top+50, r.K)); err != nil {
				return
			}
			if r, err = b.pbiReadCells(sid, vi); err != nil {
				return
			}
		}
	}
	seen := map[pbiCell]bool{}
	var all []pbiCell
	reads := 0
	collect := func(r pbiCellRead) {
		for _, c := range r.Cells {
			if !seen[c] {
				seen[c] = true
				all = append(all, c)
			}
		}
	}
	complete = true
vertical:
	for {
		// One row band: from the left edge to the right edge.
		for {
			collect(r)
			reads++
			if r.SX.Max <= 0 || r.SX.Top >= r.SX.Max-1 {
				break
			}
			if reads >= pbiMaxReads {
				complete = false
				break vertical
			}
			prev := r.SX.Top
			if r, err = b.pbiHPage(sid, vi, r, 1); err != nil {
				return
			}
			if r.SX.Top == prev {
				break
			}
		}
		if r.SY.Max <= 0 || r.SY.Top >= r.SY.Max-1 {
			break
		}
		if reads >= pbiMaxReads {
			complete = false
			break
		}
		prevY := r.SY.Top
		// Back to the left edge, then down one page.
		if r, err = b.pbiHLeft(sid, vi, r); err != nil {
			return
		}
		if err = b.pbiWheel(sid, r.CX, r.CY, 0, step(r.SY, r.K)); err != nil {
			return
		}
		if r, err = b.pbiReadCells(sid, vi); err != nil {
			return
		}
		if r.SY.Top == prevY {
			break
		}
	}
	cols, rows = pbiBuildGrid(all)
	// Leave the visual where it was found: at the top left.
	if r2, e := b.pbiHLeft(sid, vi, r); e == nil {
		r = r2
	}
	if r.SY.Top > 0 {
		_ = b.pbiWheel(sid, r.CX, r.CY, 0, -wheelPx(r.SY.Top+50, r.K))
	}
	return
}

// pbiDismissSurvey closes Microsoft's rating pop-up ("would love your perspective") if one
// is showing, by clicking its Cancel or close button; it never clicks Send. It reports
// whether a pop-up was closed. Failures are ignored: the caller carries on either way.
func (b *Client) pbiDismissSurvey(sid string) bool {
	var s struct {
		Found bool
		X, Y  float64
	}
	if err := b.pbiCall(sid, "survey()", &s); err != nil || !s.Found || s.X <= 0 {
		return false
	}
	if err := b.Mouse(sid, s.X, s.Y, "left"); err != nil {
		return false
	}
	b.Tick(sid, 400*time.Millisecond)
	return true
}

// pbiHPage moves one page sideways (dir 1 = right, -1 = left) and re-reads. It uses the
// visual's own scroll buttons, which Power BI keeps (visually hidden) for keyboard and
// screen-reader users: its columns sit in a container that is moved with `left`, which a
// wheel or scrollLeft does not reliably do. The wheel is the fallback.
func (b *Client) pbiHPage(sid string, vi int, r pbiCellRead, dir int) (pbiCellRead, error) {
	var clicked bool
	if err := b.pbiCall(sid, fmt.Sprintf("tHPage(%d,%d)", vi, dir), &clicked); err != nil {
		return r, err
	}
	if clicked {
		b.Tick(sid, pbiWheelWait)
	} else if err := b.pbiWheel(sid, r.CX, r.CY, dir*step(r.SX, r.K), 0); err != nil {
		return r, err
	}
	return b.pbiReadCells(sid, vi)
}

// pbiHLeft pages back to the left edge.
func (b *Client) pbiHLeft(sid string, vi int, r pbiCellRead) (pbiCellRead, error) {
	for try := 0; try < 40 && r.SX.Top > 0; try++ {
		prev := r.SX.Top
		var err error
		if r, err = b.pbiHPage(sid, vi, r, -1); err != nil {
			return r, err
		}
		if r.SX.Top >= prev {
			break
		}
	}
	return r, nil
}

// wheelPx converts a scroll distance into wheel pixels on a scaled visual.
func wheelPx(d int, k float64) int {
	if k <= 0 {
		k = 1
	}
	return int(float64(d)*k) + 1
}

// step is one page of scrolling, a little less than the view so bands overlap.
func step(p pbiScrollPos, k float64) int {
	if k <= 0 {
		k = 1
	}
	d := int(float64(p.View) * k * 0.7)
	if d < 40 {
		d = 40
	}
	return d
}

// pbiBuildGrid lays cells out by position: rows by Y, cells of a row by X. A first row
// that holds column headers becomes the columns.
func pbiBuildGrid(cells []pbiCell) (cols []string, rows [][]string) {
	if len(cells) == 0 {
		return nil, nil
	}
	snap := func(get func(pbiCell) int) map[int]int {
		vs := map[int]bool{}
		for _, c := range cells {
			vs[get(c)] = true
		}
		var s []int
		for v := range vs {
			s = append(s, v)
		}
		sort.Ints(s)
		m := map[int]int{}
		anchor := 0
		for i, v := range s {
			if i == 0 || v-s[i-1] >= pbiClusterGap {
				anchor = v
			}
			m[v] = anchor
		}
		return m
	}
	ys := snap(func(c pbiCell) int { return c.Y })
	xs := snap(func(c pbiCell) int { return c.X })
	type key struct{ y, x int }
	grid := map[key]pbiCell{}
	hdrRow := map[int]bool{}
	rowSet := map[int]bool{}
	for _, c := range cells {
		k := key{ys[c.Y], xs[c.X]}
		if old, ok := grid[k]; !ok || (old.T == "" && c.T != "") {
			grid[k] = c
		}
		rowSet[k.y] = true
		if c.Hdr {
			hdrRow[k.y] = true
		}
	}
	var yl []int
	for y := range rowSet {
		yl = append(yl, y)
	}
	sort.Ints(yl)
	for _, y := range yl {
		var xl []int
		for k := range grid {
			if k.y == y {
				xl = append(xl, k.x)
			}
		}
		sort.Ints(xl)
		row := make([]string, 0, len(xl))
		for _, x := range xl {
			row = append(row, grid[key{y, x}].T)
		}
		if len(row) > 0 {
			rows = append(rows, row)
		}
	}
	if len(yl) > 0 && hdrRow[yl[0]] && len(rows) > 0 {
		cols, rows = rows[0], rows[1:]
	}
	// A matrix's Total row is sticky, so its position depends on the scroll: it goes last, once.
	var body, total [][]string
	for _, r := range rows {
		if len(r) > 0 && r[0] == "Total" {
			total = [][]string{r}
		} else {
			body = append(body, r)
		}
	}
	return cols, append(body, total...)
}
