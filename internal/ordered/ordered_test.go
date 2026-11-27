package ordered

import "testing"

func TestRoundTripKeepsOrderAndUnknownKeys(t *testing.T) {
	in := `{
  "$comment": "a <b> & c",
  "zeta": 1,
  "alfa": {
    "vram_gb": 12.0,
    "lista": [],
    "obj": {},
    "nulo": null
  }
}`
	v, err := Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	out, err := Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != in {
		t.Errorf("ida y vuelta distinta:\n%s", out)
	}
}

func TestCaseInsensitiveLookup(t *testing.T) {
	o := New("Port", 1)
	if !o.Has("port") || o.Str("PORT") != "1" {
		t.Error("la busqueda deberia ignorar mayusculas")
	}
	o.Set("port", 2)
	if o.Keys()[0] != "Port" || o.Len() != 1 {
		t.Error("Set deberia conservar la grafia original")
	}
	o.Delete("PORT")
	if o.Len() != 0 {
		t.Error("Delete")
	}
}

func TestTruthyAndStr(t *testing.T) {
	if Truthy(nil) || Truthy("") || Truthy(false) || !Truthy("x") || !Truthy(true) {
		t.Error("Truthy")
	}
	if Str(true) != "True" || Str(nil) != "" || Str([]any{"a", "b"}) != "a b" {
		t.Error("Str")
	}
}
