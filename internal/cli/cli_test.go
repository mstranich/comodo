package cli

import (
	"strings"
	"testing"
)

// commandOf devuelve los patrones de la tabla que aceptan un nombre.
func commandOf(name string) []string {
	var out []string
	for _, c := range Commands {
		if match(c.Pattern, name) {
			out = append(out, c.Pattern)
		}
	}
	return out
}

func TestNoAliasMatchesTwoCommands(t *testing.T) {
	for _, c := range Commands {
		for _, alias := range strings.Split(c.Pattern, "|") {
			alias = strings.ReplaceAll(alias, `\?`, "?")
			if got := commandOf(alias); len(got) != 1 {
				t.Errorf("'%s' coincide con %d comandos: %v", alias, len(got), got)
			}
		}
	}
}

func TestCommandSurface(t *testing.T) {
	for _, name := range []string{"install", "reset", "flag", "provision", "manager", "nodes", "accel", "doctor", "start"} {
		if len(commandOf(name)) != 1 {
			t.Errorf("falta el comando '%s'", name)
		}
	}
	// set y unset viven bajo flag/provision/manager; setup y uninstall se retiraron.
	for _, name := range []string{"set", "unset", "setup", "uninstall"} {
		if len(commandOf(name)) != 0 {
			t.Errorf("'%s' no deberia ser un comando de primer nivel", name)
		}
	}
	// Los espacios de ajustes estan separados.
	if commandOf("flag")[0] == commandOf("provision")[0] {
		t.Error("flag y provision deberian ser entradas distintas")
	}
}

func TestSplitKeyValue(t *testing.T) {
	tests := []struct {
		first, second, key, value string
		ok                        bool
	}{
		{"port", "8189", "port", "8189", true},
		{"port=8189", "", "port", "8189", true},
		{"extra_args=--a=b", "", "extra_args", "--a=b", true},
		{"port=8189", "otro", "", "", false},
		{"lowvram", "", "lowvram", "", true},
	}
	for _, tt := range tests {
		k, v, ok := splitKeyValue(tt.first, tt.second)
		if k != tt.key || v != tt.value || ok != tt.ok {
			t.Errorf("splitKeyValue(%q, %q) = %q, %q, %v", tt.first, tt.second, k, v, ok)
		}
	}
}

func TestFlagsIgnoreCaseAndDashes(t *testing.T) {
	a := args{"--LowVram", "-port", "8189"}
	if !a.flag("lowvram") || a.option("port") != "8189" || a.flag("highvram") {
		t.Error("flags mal interpretados")
	}
}

func TestUsageExitCodes(t *testing.T) {
	// Por si algun caso llegara a leer la configuracion.
	t.Setenv("COMODO_ROOT", t.TempDir())
	for _, argv := range [][]string{
		{"comando-que-no-existe"},
		{"accel", "bogus"},
		{"flag", "apply"},
		{"flag", "set"},
		{"start", "--port", "99999"},
		{"manager", "set", "clave"},
	} {
		if code := Main(argv); code != ExitUsage {
			t.Errorf("%v devolvio %d, quiero %d", argv, code, ExitUsage)
		}
	}
}
