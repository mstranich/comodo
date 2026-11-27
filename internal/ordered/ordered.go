// Package ordered modela un objeto JSON que conserva el orden de sus claves y
// las busca sin distinguir mayusculas, igual que un PSCustomObject.
//
// etc/config.json se lee y se reescribe entero: con un struct se perderian
// las claves que no conoce el gestor (como '$comment' de la plantilla o los
// interruptores de runtime que anade cada acelerador) y cambiaria el orden.
package ordered

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// Object es un objeto JSON ordenado. Su valor cero es un objeto vacio valido.
// Los valores posibles son: nil, bool, json.Number, string, []any y *Object.
type Object struct {
	keys []string
	vals map[string]any // indexado por la clave en minusculas
}

// New crea un objeto con pares clave, valor en orden.
func New(pairs ...any) *Object {
	o := &Object{}
	for i := 0; i+1 < len(pairs); i += 2 {
		o.Set(pairs[i].(string), pairs[i+1])
	}
	return o
}

func (o *Object) index(key string) int {
	lk := strings.ToLower(key)
	for i, k := range o.keys {
		if strings.ToLower(k) == lk {
			return i
		}
	}
	return -1
}

// Has indica si existe la clave.
func (o *Object) Has(key string) bool { return o != nil && o.index(key) >= 0 }

// Get devuelve el valor de la clave y si existia.
func (o *Object) Get(key string) (any, bool) {
	if o == nil || o.vals == nil {
		return nil, false
	}
	v, ok := o.vals[strings.ToLower(key)]
	return v, ok
}

// Value devuelve el valor de la clave, o nil si no existe.
func (o *Object) Value(key string) any {
	v, _ := o.Get(key)
	return v
}

// Set asigna un valor; si la clave existe conserva su posicion y su grafia.
func (o *Object) Set(key string, v any) {
	if o.vals == nil {
		o.vals = map[string]any{}
	}
	if o.index(key) < 0 {
		o.keys = append(o.keys, key)
	}
	o.vals[strings.ToLower(key)] = v
}

// SetDefault asigna el valor solo si la clave no existe.
func (o *Object) SetDefault(key string, v any) {
	if !o.Has(key) {
		o.Set(key, v)
	}
}

// Delete elimina la clave si existe.
func (o *Object) Delete(key string) {
	i := o.index(key)
	if i < 0 {
		return
	}
	o.keys = append(o.keys[:i], o.keys[i+1:]...)
	delete(o.vals, strings.ToLower(key))
}

// Keys devuelve las claves en orden, con su grafia original.
func (o *Object) Keys() []string {
	if o == nil {
		return nil
	}
	return append([]string(nil), o.keys...)
}

// Len devuelve el numero de claves.
func (o *Object) Len() int {
	if o == nil {
		return 0
	}
	return len(o.keys)
}

// Obj devuelve el valor de la clave como objeto, o nil.
func (o *Object) Obj(key string) *Object {
	v, _ := o.Value(key).(*Object)
	return v
}

// List devuelve el valor de la clave como lista. Un valor suelto se trata
// como lista de un elemento y nil como lista vacia, igual que @() en PowerShell.
func (o *Object) List(key string) []any { return AsList(o.Value(key)) }

// Str devuelve el valor de la clave como texto, al estilo de "$valor".
func (o *Object) Str(key string) string { return Str(o.Value(key)) }

// Bool devuelve el valor de la clave convertido a booleano, como [bool].
func (o *Object) Bool(key string) bool { return Truthy(o.Value(key)) }

// AsList normaliza un valor a lista.
func AsList(v any) []any {
	switch t := v.(type) {
	case nil:
		return nil
	case []any:
		return t
	default:
		return []any{t}
	}
}

// Objects devuelve los elementos de la lista que son objetos.
func Objects(v any) []*Object {
	var out []*Object
	for _, e := range AsList(v) {
		if o, ok := e.(*Object); ok {
			out = append(out, o)
		}
	}
	return out
}

// Truthy replica la conversion [bool] de PowerShell.
func Truthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case json.Number:
		f, err := t.Float64()
		return err == nil && f != 0
	case int:
		return t != 0
	case float64:
		return t != 0
	case string:
		return t != ""
	case []any:
		return len(t) > 0
	default:
		return true
	}
}

// Str replica la interpolacion "$valor" de PowerShell.
func Str(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case bool:
		if t {
			return "True"
		}
		return "False"
	case json.Number:
		return t.String()
	case string:
		return t
	case []any:
		parts := make([]string, len(t))
		for i, e := range t {
			parts[i] = Str(e)
		}
		return strings.Join(parts, " ")
	default:
		return fmt.Sprint(t)
	}
}

// Parse decodifica JSON conservando el orden de las claves.
func Parse(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	dec.UseNumber()
	v, err := parseValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("contenido sobrante tras el JSON")
	}
	return v, nil
}

func parseValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			o := &Object{}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				k, _ := kt.(string)
				v, err := parseValue(dec)
				if err != nil {
					return nil, err
				}
				o.Set(k, v)
			}
			_, err := dec.Token()
			return o, err
		case '[':
			list := []any{}
			for dec.More() {
				v, err := parseValue(dec)
				if err != nil {
					return nil, err
				}
				list = append(list, v)
			}
			_, err := dec.Token()
			return list, err
		}
		return nil, fmt.Errorf("delimitador inesperado %v", t)
	default:
		return t, nil
	}
}

// Marshal serializa con sangria de dos espacios.
func Marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	if err := write(&b, v, 0); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// MarshalCompact serializa sin espacios.
func MarshalCompact(v any) ([]byte, error) {
	var b bytes.Buffer
	if err := write(&b, v, -1); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func newline(b *bytes.Buffer, depth int) {
	if depth < 0 {
		return
	}
	b.WriteByte('\n')
	b.WriteString(strings.Repeat("  ", depth))
}

func write(b *bytes.Buffer, v any, depth int) error {
	next := depth
	if depth >= 0 {
		next = depth + 1
	}
	sep := ": "
	if depth < 0 {
		sep = ":"
	}
	switch t := v.(type) {
	case *Object:
		if t.Len() == 0 {
			b.WriteString("{}")
			return nil
		}
		b.WriteByte('{')
		for i, k := range t.keys {
			if i > 0 {
				b.WriteByte(',')
			}
			newline(b, next)
			kb, _ := encode(k)
			b.Write(kb)
			b.WriteString(sep)
			if err := write(b, t.vals[strings.ToLower(k)], next); err != nil {
				return err
			}
		}
		newline(b, depth)
		b.WriteByte('}')
	case []any:
		if len(t) == 0 {
			b.WriteString("[]")
			return nil
		}
		b.WriteByte('[')
		for i, e := range t {
			if i > 0 {
				b.WriteByte(',')
			}
			newline(b, next)
			if err := write(b, e, next); err != nil {
				return err
			}
		}
		newline(b, depth)
		b.WriteByte(']')
	default:
		enc, err := encode(t)
		if err != nil {
			return err
		}
		b.Write(enc)
	}
	return nil
}

// encode serializa un escalar sin escapar <, > y &, que en rutas y
// argumentos solo estorban al leer el archivo a mano.
func encode(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}
