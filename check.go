package txtab

import (
	"fmt"
	"slices"
	"strings"
)

// What only a validator reports about the core: keys, required values, types.

func checkPrimaryKeys(d *Doc) {
	for _, t := range d.Tables {
		at, ok := t.positions(t.PrimaryKey)
		if !t.Read || !ok || len(at) == 0 {
			continue
		}
		seen := make(map[string]bool, len(t.Records))
		for _, r := range t.Records {
			key, ok := keyOf(r, at)
			if ok && !seen[key] {
				seen[key] = true
				continue
			}
			what := "a null"
			if ok {
				var all []string
				for _, p := range at {
					all = append(all, r[p].Text)
				}
				what = strings.Join(all, ",") + " is there twice"
			}
			d.report("primary-key-violation", t.Line, t.Label()+", "+what)
			break
		}
	}
}

func checkValues(d *Doc) {
	for _, t := range d.Tables {
		for _, c := range t.Columns {
			checkColumn(d, t, c)
		}
		if !t.Read {
			continue
		}
		for _, names := range t.Unique {
			if at, ok := t.positions(names); ok && t.repeated(at) {
				set := strings.Join(names, ",")
				d.report("constraint-violation", t.setLines[set], "unique "+set)
			}
		}
	}
}

// repeated says whether two records have the same values at some positions. Nulls are not compared.
func (t *Table) repeated(at []int) bool {
	seen := make(map[string]bool, len(t.Records))
	return slices.ContainsFunc(t.Records, func(r Record) bool {
		key, ok := keyOf(r, at)
		again := ok && seen[key]
		seen[key] = ok
		return again
	})
}

func checkColumn(d *Doc, t *Table, c *Column) {
	a, p := &c.Attrs, c.Position
	bound := t.Read && p >= 0 && t.Width >= 0
	// find gives the first value that is not null and is wrong
	find := func(wrong func(string) bool) (string, bool) {
		if bound {
			for _, r := range t.Records {
				if !r[p].Null && wrong(r[p].Text) {
					return r[p].Text, true
				}
			}
		}
		return "", false
	}
	if a.Flag("required") && bound && slices.ContainsFunc(t.Records, func(r Record) bool { return r[p].Null }) {
		d.report("constraint-violation", c.Line, "required, "+c.label())
	}
	if a.Flag("unique") && bound && t.repeated([]int{p}) {
		d.report("constraint-violation", c.Line, "unique, "+c.label())
	}
	typ, typed := c.Type()
	if enum, ok := a.Lookup("enum"); ok {
		known := map[string]bool{}
		for x := range strings.SplitSeq(enum, "|") {
			known[x] = true
		}
		other := func(v string) bool { return !known[v] }
		if typed && typ.Array {
			other = func(v string) bool {
				all, _ := elements(v)
				return slices.ContainsFunc(all, func(x string) bool {
					if s, ok := jsonString(x); ok {
						return !known[s]
					}
					return x != "null" && !known[x]
				})
			}
		}
		if v, ok := find(other); ok {
			d.report("constraint-violation", c.Line, fmt.Sprintf("enum, %s has %q", c.label(), v))
		}
	}
	if !typed {
		return
	}
	fits := typ.fitter(a)
	v, wrong := find(func(v string) bool { return !fits(v) })
	if x, ok := defaultOf(a); ok && !wrong {
		v, wrong = x, !fits(x)
	}
	if wrong {
		d.report("type-mismatch", c.Line, fmt.Sprintf("%s %s has %q", c.label(), typ, v))
	}
}

// defaultOf gives default= as it is meant, without escapes.
func defaultOf(a *Attrs) (string, bool) {
	v, ok := a.Lookup("default")
	if a.Get("escape") == "backslash" {
		v = unescape(v)
	}
	return v, ok
}
