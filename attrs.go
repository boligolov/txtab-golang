package txtab

import (
	"bytes"
	"encoding/json"
	"fmt"
	"iter"
	"maps"
	"slices"
)

// Map is a map that keeps its keys in the order in which they were added. The zero value is empty and ready to use.
// A copy shares the content: see [Map.Clone].
type Map[V any] struct {
	keys   []string
	values map[string]V
}

// Get gives the value of a key, or the zero value.
func (m *Map[V]) Get(key string) V { return m.values[key] }

// Lookup gives the value of a key, and whether it is there.
func (m *Map[V]) Lookup(key string) (V, bool) {
	v, ok := m.values[key]
	return v, ok
}

// Has says whether a key is there.
func (m *Map[V]) Has(key string) bool {
	_, ok := m.values[key]
	return ok
}

// Len is the number of keys.
func (m *Map[V]) Len() int { return len(m.keys) }

// Keys gives the keys in their order.
func (m *Map[V]) Keys() []string { return slices.Clone(m.keys) }

// All goes through the keys and values in their order.
func (m *Map[V]) All() iter.Seq2[string, V] {
	return func(yield func(string, V) bool) {
		for _, k := range m.keys {
			if !yield(k, m.values[k]) {
				return
			}
		}
	}
}

// Set changes the value of a key; a new key goes to the end.
func (m *Map[V]) Set(key string, v V) {
	if m.values == nil {
		m.values = map[string]V{}
	}
	if _, ok := m.values[key]; !ok {
		m.keys = append(m.keys, key)
	}
	m.values[key] = v
}

// Delete takes a key out, and says whether it was there.
func (m *Map[V]) Delete(key string) bool {
	if !m.Has(key) {
		return false
	}
	delete(m.values, key)
	m.keys = slices.DeleteFunc(m.keys, func(k string) bool { return k == key })
	return true
}

// Clone gives a map of its own with the same keys and values.
func (m *Map[V]) Clone() Map[V] { return Map[V]{slices.Clone(m.keys), maps.Clone(m.values)} }

// MarshalJSON writes an object with the keys in their order.
func (m Map[V]) MarshalJSON() ([]byte, error) {
	out := []byte{'{'}
	for i, k := range m.keys {
		if i > 0 {
			out = append(out, ',')
		}
		key, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		v, err := json.Marshal(m.values[k])
		if err != nil {
			return nil, err
		}
		out = append(append(append(out, key...), ':'), v...)
	}
	return append(out, '}'), nil
}

// UnmarshalJSON reads an object and keeps the order of its keys.
func (m *Map[V]) UnmarshalJSON(data []byte) error {
	*m = Map[V]{}
	d := json.NewDecoder(bytes.NewReader(data))
	t, err := d.Token()
	if err != nil || t == nil {
		return err
	}
	if t != json.Delim('{') {
		return fmt.Errorf("txtab: %v instead of an object", t)
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return err
		}
		var v V
		if err := d.Decode(&v); err != nil {
			return err
		}
		m.Set(key.(string), v)
	}
	return nil
}

// Attrs are the keys of a system line as they are written: name=amount null=NA null=-.
//
// A key that may be repeated (null, true, false, sql-type) has all its values, any other has one. The zero value is
// empty and ready to use. A copy shares the content: see [Attrs.Clone].
type Attrs struct {
	m Map[[]string]
}

// NewAttrs makes attributes of keys and values that follow one another: NewAttrs("name", "id", "type", "long").
// A key that is given again gets one more value.
func NewAttrs(pairs ...string) Attrs {
	if len(pairs)%2 != 0 {
		panic("txtab.NewAttrs: a key without a value")
	}
	var a Attrs
	for i := 0; i < len(pairs); i += 2 {
		a.Add(pairs[i], pairs[i+1])
	}
	return a
}

// Get gives the value of a key, the last one when it has several; "" when there is none.
func (a *Attrs) Get(key string) string {
	v, _ := a.Lookup(key)
	return v
}

// Lookup gives the value of a key, and whether it is there.
func (a *Attrs) Lookup(key string) (string, bool) {
	if all := a.m.Get(key); len(all) > 0 {
		return all[len(all)-1], true
	}
	return "", false
}

// Values gives all values of a key that may be repeated.
func (a *Attrs) Values(key string) []string { return a.m.Get(key) }

// Has says whether a key is there.
func (a *Attrs) Has(key string) bool { return a.m.Has(key) }

// Flag says whether a key such as required is set to 1.
func (a *Attrs) Flag(key string) bool { return a.Get(key) == "1" }

// Keys gives the keys in their order.
func (a *Attrs) Keys() []string { return a.m.Keys() }

// All goes through the keys with their values.
func (a *Attrs) All() iter.Seq2[string, []string] { return a.m.All() }

// Len is the number of keys.
func (a *Attrs) Len() int { return a.m.Len() }

// Set replaces the values of a key; a new key goes to the end.
func (a *Attrs) Set(key string, values ...string) { a.m.Set(key, slices.Clone(values)) }

// Add gives a key one more value.
func (a *Attrs) Add(key, value string) { a.m.Set(key, append(slices.Clip(a.m.Get(key)), value)) }

// Delete takes a key out, and says whether it was there.
func (a *Attrs) Delete(key string) bool { return a.m.Delete(key) }

// Clone gives attributes of its own with the same keys and values.
func (a *Attrs) Clone() Attrs { return Attrs{a.m.Clone()} }
