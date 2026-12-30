package txtab

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
)

var metaNames = map[string]string{
	"source": "Source", "comment": "About", "grain": "One row is", "as-of": "As of", "exported": "Exported", "created": "Written",
	"author": "Author", "license": "License", "tool": "Tool", "tags": "Tags",
}

// asText gives a text from the file so that Markdown and HTML show it as it is.
func asText(s string) string {
	var out strings.Builder
	for _, c := range s {
		if strings.ContainsRune("\\`*_[]<>|#", c) {
			out.WriteByte('\\')
		}
		if c == '&' {
			out.WriteString("&amp;")
		} else {
			out.WriteRune(c)
		}
	}
	return strings.Join(strings.Fields(out.String()), " ")
}

var codeEscapes = strings.NewReplacer("\n", `\n`, "\r", `\r`, "|", `\|`)

// asCode gives a value or a name in a code span.
func asCode(s string) string {
	s = codeEscapes.Replace(s)
	fence := "`"
	for strings.Contains(s, fence) {
		fence += "`"
	}
	if len(fence) > 1 || s != strings.TrimSpace(s) || s == "" {
		return fence + " " + s + " " + fence
	}
	return fence + s + fence
}

func asCodes(all []string) string {
	out := make([]string, len(all))
	for i, s := range all {
		out[i] = asCode(s)
	}
	return strings.Join(out, ", ")
}

type markdown struct {
	doc *Doc
	out []string
}

func (m *markdown) add(lines ...string) { m.out = append(m.out, lines...) }

// list adds lines with an empty one after them.
func (m *markdown) list(lines []string) {
	if len(lines) > 0 {
		m.add(append(lines, "")...)
	}
}

// grid adds a table without the columns that are empty everywhere.
func (m *markdown) grid(head []string, rows [][]string) {
	var keep []int
	for i := range head {
		if slices.ContainsFunc(rows, func(r []string) bool { return r[i] != "" }) {
			keep = append(keep, i)
		}
	}
	line := func(cells []string) string {
		var some []string
		for _, i := range keep {
			some = append(some, cells[i])
		}
		return "| " + strings.Join(some, " | ") + " |"
	}
	m.add(line(head), "|"+strings.Repeat(" --- |", len(keep)))
	for _, r := range rows {
		m.add(line(r))
	}
	m.add("")
}

func (m *markdown) meta(all *Map[string]) {
	var out []string
	for k, v := range all.All() {
		s := "- " + orElse(metaNames[k], asText(k))
		if v != "" {
			s += ": " + asText(v)
		}
		out = append(out, s)
	}
	m.list(out)
}

func (m *markdown) notes(table int, primaryKey []string) (out []string) {
	for _, n := range m.doc.Notes {
		if n.Table != table {
			continue
		}
		var at, by []string
		var key []string
		for i, v := range n.Keys.Values("key") {
			name := ""
			if i < len(primaryKey) {
				name = primaryKey[i]
			}
			key = append(key, asCode(name)+" = "+asCode(v))
		}
		if len(key) > 0 {
			at = append(at, strings.Join(key, ", "))
		} else if n.Row >= 0 {
			at = append(at, fmt.Sprintf("record %d", n.Row+1))
		}
		if col, ok := n.Keys.Lookup("col"); ok {
			at = append(at, asCode(col))
		}
		for _, k := range []string{"author", "created"} {
			if v := n.Keys.Get(k); v != "" {
				by = append(by, asText(v))
			}
		}
		s := "- " + strings.Join(at, ", ")
		if len(at) > 0 {
			s += ": "
		}
		s += asText(n.Text)
		if len(by) > 0 {
			s += " (" + strings.Join(by, ", ") + ")"
		}
		out = append(out, s)
	}
	return out
}

var ruleNames = [][2]string{
	{"min", "from"}, {"max", "to"}, {"len-min", "length from"}, {"len-max", "length to"}, {"pattern", "matches"}, {"default", "default"},
	{"default-by", "default"}, {"codelist", "codes of"}, {"references", "refers to"},
}

// rulesOf says what the values of a column may be.
func rulesOf(a *Attrs, primaryKey []string) string {
	var out []string
	if n, ok := a.Lookup("name"); ok && slices.Contains(primaryKey, n) {
		out = append(out, "primary key")
	} else if a.Flag("required") {
		out = append(out, "required")
	}
	if a.Flag("unique") {
		out = append(out, "unique")
	}
	if a.Flag("identity") {
		out = append(out, "numbered by the database")
	}
	if e, ok := a.Lookup("enum"); ok {
		out = append(out, "one of "+asCodes(strings.Split(e, "|")))
	}
	for _, r := range ruleNames {
		if v, ok := a.Lookup(r[0]); ok {
			out = append(out, r[1]+" "+asCode(v))
		}
	}
	return strings.Join(out, ", ")
}

func (m *markdown) table(t *Table) {
	m.add("## "+asText(t.Label()), "")
	if d := t.Keys.Get("description"); d != "" {
		m.add(asText(d), "")
	}
	if !t.Implicit { // else it is the file's, and is there already
		m.meta(&t.Meta)
	}
	var facts []string
	count := t.Rows
	if t.Read {
		count = len(t.Records)
	}
	if count == 1 {
		facts = append(facts, "1 record")
	} else if count >= 0 {
		facts = append(facts, fmt.Sprintf("%d records", count))
	}
	if t.Reference != "" {
		facts = append(facts, "in "+asCode(t.Reference))
	}
	if len(facts) > 0 {
		m.add(strings.Join(facts, ", ")+".", "")
	}
	m.columns(t)
	for col, labels := range t.Labels.All() {
		m.add("Values of "+asCode(col)+":", "")
		var rows [][]string
		for v, label := range labels.All() {
			rows = append(rows, []string{asCode(v), asText(label)})
		}
		m.grid([]string{"Value", "Meaning"}, rows)
	}
	var keys []string
	if len(t.PrimaryKey) > 0 {
		keys = append(keys, "- Primary key: "+asCodes(t.PrimaryKey))
	}
	for _, u := range t.Unique {
		keys = append(keys, "- Unique: "+asCodes(u))
	}
	for _, f := range t.ForeignKeys {
		s := fmt.Sprintf("- %s → %s (%s)", asCodes(f.Columns), asCode(f.Table), asCodes(f.Target))
		if f.OnDelete != "" {
			s += ", on delete: " + f.OnDelete
		}
		if f.OnUpdate != "" {
			s += ", on update: " + f.OnUpdate
		}
		keys = append(keys, s)
	}
	m.list(keys)
	if notes := m.notes(t.Position, t.PrimaryKey); len(notes) > 0 {
		m.add("### Notes", "")
		m.list(notes)
	}
	m.sql(t.Position, "###")
}

func (m *markdown) columns(t *Table) {
	type row struct {
		position int
		cells    []string
	}
	var rows []row
	described := map[int]bool{}
	for _, c := range t.Columns {
		a := &c.Attrs
		typ, unit := a.Get("type"), asText(a.Get("unit"))
		if a.Has("type") {
			if a.Flag("unsigned") {
				typ += " unsigned"
			}
			typ = asCode(typ)
		}
		if u, ok := strings.CutPrefix(a.Get("unit"), "@"); ok {
			unit = "see " + asCode(u)
		}
		p := c.Position
		if p < 0 {
			p = c.index
		}
		if p < 0 {
			p = math.MaxInt
		}
		described[c.Position] = true
		rows = append(rows, row{p, []string{asCode(c.label()), asText(a.Get("title")), typ, unit, rulesOf(a, t.PrimaryKey), asText(a.Get("description"))}})
	}
	for p, h := range t.HeaderCells {
		if !described[p] {
			rows = append(rows, row{p, []string{asCode(orElse(h, fmt.Sprintf("column %d", p))), "", "", "", "", ""}})
		}
	}
	if len(rows) == 0 {
		return
	}
	slices.SortStableFunc(rows, func(a, b row) int { return cmp.Compare(a.position, b.position) })
	var cells [][]string
	for _, r := range rows {
		cells = append(cells, r.cells)
	}
	m.grid([]string{"Column", "Title", "Type", "Unit", "Values", "Description"}, cells)
}

func (m *markdown) sql(table int, level string) {
	titled := false
	for _, s := range m.doc.SQL {
		if s.Table != table || s.Keyword != "sql-dql" {
			continue
		}
		if !titled {
			titled = true
			m.add(level+" Queries", "")
		}
		body, fence := s.Statement, "```"
		if s.Script != "" {
			body = "-- see " + s.Script
		}
		if strings.Contains(body, fence) {
			fence = "````"
		}
		m.add(fence+"sql", "-- "+s.Dialect, body, fence, "")
	}
}

// Markdown gives the description of a file as a page for people: what the tables hold.
func (d *Doc) Markdown(title string) string {
	m := &markdown{doc: d}
	m.add("# "+asText(title), "")
	m.meta(&d.Meta)
	m.list(m.notes(-1, nil))
	m.sql(-1, "##")
	for _, t := range d.Tables {
		m.table(t)
	}
	return strings.TrimRight(strings.Join(m.out, "\n"), "\n") + "\n"
}
