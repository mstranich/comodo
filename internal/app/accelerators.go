package app

import (
	"strconv"
	"strings"

	"comodo/internal/ordered"
	"comodo/internal/ui"
)

// ShowAcceleratorList lista el registro de aceleradores.
func ShowAcceleratorList() bool {
	ui.StepHeader("Aceleradores")
	cfg := LoadConfig()
	// Igual que provision apply y doctor: poner al dia el registro antes.
	if SyncAcceleratorRegistry(cfg) {
		SaveConfig(cfg)
	}
	all := ordered.Objects(cfg.Value("accelerators"))
	if len(all) == 0 {
		ui.Info("Sin registro todavia. Ejecuta: .\\comodo.ps1 probe")
		return true
	}
	for _, a := range all {
		estado := ui.Yellow + "[inactivo]" + ui.Reset
		if a.Bool("enabled") {
			estado = ui.Green + "[activo]" + ui.Reset
		}
		ui.Println("\n  " + ui.Bold + ui.Yellow + "* " + a.Str("key") + ui.Reset + " " + estado)
		ui.Println("    " + ui.Gray + "- paquete:" + ui.Reset + " " + a.Str("package") + "  (extra: " + a.Str("extra") + ")")
		minimum, _ := strconv.ParseFloat(a.Str("min_compute"), 64)
		ui.Println("    " + ui.Gray + "- minimo:" + ui.Reset + "  sm_" + strconv.FormatFloat(minimum, 'f', 1, 64))
		if a.Bool("runtime_flag") {
			ui.Println("    " + ui.Gray + "- flag:" + ui.Reset + "    " + a.Str("runtime_flag"))
		}
		if r := a.Str("reason"); r != "" {
			ui.Println("    " + ui.Gray + "- motivo:" + ui.Reset + "  " + r)
		}
	}
	ui.Println("")
	ui.Info("Activar/desactivar: .\\comodo.ps1 accel <enable|disable> <clave>")
	return true
}

// SetAcceleratorEnabled activa o desactiva un acelerador del registro.
func SetAcceleratorEnabled(name string, enabled bool) bool {
	cfg := LoadConfig()
	if SyncAcceleratorRegistry(cfg) {
		SaveConfig(cfg)
	}

	key := ResolveAcceleratorKey(cfg, name)
	if key == "" {
		ui.Error("Acelerador no reconocido: '" + name + "'.")
		var keys []string
		for _, a := range ordered.Objects(cfg.Value("accelerators")) {
			keys = append(keys, a.Str("key"))
		}
		if len(keys) > 0 {
			ui.Info("Disponibles: " + strings.Join(keys, ", "))
		} else {
			ui.Info("El registro esta vacio. Ejecuta: .\\comodo.ps1 probe")
		}
		return false
	}
	accel := Accelerator(cfg, key)

	// Se permite forzar uno que el hardware no soporta, pero no en silencio.
	if enabled {
		if fresh := probeAccelerators(cfg); fresh != nil {
			for _, v := range fresh {
				if strings.EqualFold(v.Str("key"), key) && !v.Bool("enabled") {
					ui.Warn("El hardware detectado no lo soporta: " + v.Str("reason") + ".")
					ui.Warn("Se activa igualmente; puede fallar al instalar o al arrancar.")
					break
				}
			}
		}
	}

	accel.Set("enabled", enabled)
	// Los que tienen flag de arranque llevan ademas interruptor de runtime.
	if accel.Bool("runtime_flag") {
		cfg.Obj("runtime").Set(key, enabled)
	}
	SaveConfig(cfg)

	verbo := "desactivado"
	if enabled {
		verbo = "activado"
	}
	ui.Success("Acelerador '" + key + "' " + verbo + ".")
	ui.Info("Aplica los cambios con: .\\comodo.ps1 provision apply")
	return true
}
