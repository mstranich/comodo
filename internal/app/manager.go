package app

// config.ini pertenece a ComfyUI-Manager y vive dentro del directorio de
// instalacion, que 'reset' elimina entero. Por eso lo que fija el usuario se
// guarda ademas en etc/config.json (seccion 'manager') y se reaplica tras
// cada 'provision apply'.

import (
	"os"
	"path/filepath"
	"strings"

	"comodo/internal/ordered"
	"comodo/internal/ui"
)

// ManagerConfigPath devuelve la ruta de config.ini, o "" si no existe.
func ManagerConfigPath() string {
	cfg := LoadConfig()
	p := filepath.Join(Root(), cfg.Obj("install").Str("install_dir"), "user", "__manager", "config.ini")
	if exists(p) {
		return p
	}
	return ""
}

// iniEntry es una clave del .ini con su valor.
type iniEntry struct{ Key, Value string }

func readLines(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	text := strings.TrimPrefix(string(data), string(rune(0xFEFF)))
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// ReadIni lee un .ini plano en orden. Solo contempla [default], la unica
// seccion que usa ComfyUI-Manager.
func ReadIni(path string) []iniEntry {
	var out []iniEntry
	for _, line := range readLines(path) {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, ";") || strings.HasPrefix(t, "[") {
			continue
		}
		i := strings.Index(t, "=")
		if i < 1 {
			continue
		}
		key := strings.TrimSpace(t[:i])
		val := strings.TrimSpace(t[i+1:])
		replaced := false
		for j := range out {
			if strings.EqualFold(out[j].Key, key) {
				out[j].Value = val
				replaced = true
			}
		}
		if !replaced {
			out = append(out, iniEntry{key, val})
		}
	}
	return out
}

func iniLookup(entries []iniEntry, key string) (string, bool) {
	for _, e := range entries {
		if strings.EqualFold(e.Key, key) {
			return e.Value, true
		}
	}
	return "", false
}

// SetIniValue cambia una clave reescribiendo linea a linea, para conservar
// comentarios, orden y las claves que el Manager anada en el futuro.
func SetIniValue(path, key, value string) {
	var out []string
	written := false
	for _, line := range readLines(path) {
		t := strings.TrimSpace(line)
		i := strings.Index(t, "=")
		if i > 0 && !strings.HasPrefix(t, "#") && !strings.HasPrefix(t, ";") &&
			strings.EqualFold(strings.TrimSpace(t[:i]), key) {
			out = append(out, key+" = "+value)
			written = true
		} else {
			out = append(out, line)
		}
	}
	if !written {
		// Clave nueva: va al final de [default].
		out = append(out, key+" = "+value)
	}
	if err := os.WriteFile(path, []byte(strings.Join(out, "\r\n")+"\r\n"), 0o644); err != nil {
		ui.Error("No se pudo escribir " + path + ": " + err.Error())
	}
}

func managerOverrides(cfg *ordered.Object) *ordered.Object {
	cfg.SetDefault("manager", &ordered.Object{})
	o := cfg.Obj("manager")
	if o == nil {
		o = &ordered.Object{}
		cfg.Set("manager", o)
	}
	return o
}

// SyncManagerConfig reaplica sobre config.ini lo guardado en etc/config.json.
// Devuelve si se aplico algo.
func SyncManagerConfig() bool {
	cfg := LoadConfig()
	overrides := managerOverrides(cfg)
	if overrides.Len() == 0 {
		return false
	}
	ini := ManagerConfigPath()
	if ini == "" {
		ui.Info("ComfyUI-Manager no esta instalado; sus ajustes se aplicaran cuando lo este.")
		return false
	}
	current := ReadIni(ini)
	var applied []string
	for _, k := range overrides.Keys() {
		want := overrides.Str(k)
		have, _ := iniLookup(current, k)
		if !strings.EqualFold(have, want) {
			SetIniValue(ini, k, want)
			applied = append(applied, k)
		}
	}
	if len(applied) > 0 {
		ui.Success("Ajustes de ComfyUI-Manager reaplicados: " + strings.Join(applied, ", "))
		ui.Info("Se leen al arrancar; reinicia ComfyUI para que surtan efecto.")
		return true
	}
	return false
}

// ShowManagerConfig muestra config.ini marcando lo que fijo el usuario.
func ShowManagerConfig() bool {
	ui.StepHeader("Ajustes de ComfyUI-Manager (config.ini)")
	cfg := LoadConfig()
	overrides := managerOverrides(cfg)

	ini := ManagerConfigPath()
	if ini == "" {
		ui.Warn("ComfyUI-Manager no esta instalado; no hay config.ini.")
		if overrides.Len() > 0 {
			ui.Info("Valores guardados, pendientes de aplicar:")
			for _, k := range overrides.Keys() {
				ui.KeyVal(k, overrides.Str(k))
			}
		}
		return true
	}

	ui.Info("Archivo: " + ini)
	ui.Println("")
	for _, e := range ReadIni(ini) {
		val := e.Value
		if val == "" {
			val = "(vacio)"
		}
		if overrides.Has(e.Key) {
			val += "   " + ui.Green + "[fijado]" + ui.Reset
		}
		ui.KeyVal(e.Key, val)
	}
	ui.Println("")
	ui.Info("Cambiar: .\\comodo.ps1 manager set <clave> <valor>")
	return true
}

// SetManagerSetting fija una clave de config.ini y la guarda para reaplicarla.
func SetManagerSetting(key, value string) bool {
	cfg := LoadConfig()
	overrides := managerOverrides(cfg)
	ini := ManagerConfigPath()

	if ini != "" {
		current := ReadIni(ini)
		if _, ok := iniLookup(current, key); !ok {
			ui.Warn("'" + key + "' no existe hoy en config.ini; se anadira igualmente.")
			var keys []string
			for _, e := range current {
				keys = append(keys, e.Key)
			}
			ui.Info("Claves actuales: " + strings.Join(keys, ", "))
		}
		SetIniValue(ini, key, value)
		ui.Success("config.ini: " + key + " = " + value)
	} else {
		ui.Warn("ComfyUI-Manager no esta instalado; se guarda para aplicarlo tras 'provision apply'.")
	}

	overrides.Set(key, value)
	SaveConfig(cfg)
	ui.Info("Guardado en etc/config.json; se reaplica tras cada 'provision apply'.")
	ui.Info("ComfyUI lee config.ini al arrancar: reinicialo con el servidor detenido.")
	return true
}

// ResetManagerSetting deja de fijar una clave; config.ini conserva su valor.
func ResetManagerSetting(key string) bool {
	cfg := LoadConfig()
	overrides := managerOverrides(cfg)
	if !overrides.Has(key) {
		ui.Warn("'" + key + "' no estaba fijado por el gestor.")
		return false
	}
	overrides.Delete(key)
	SaveConfig(cfg)
	ui.Success("'" + key + "' ya no lo fija el gestor.")
	ui.Info("config.ini conserva su valor actual; cambialo con 'manager set' si hace falta.")
	return true
}
