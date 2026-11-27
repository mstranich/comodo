package app

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"strings"

	"comodo/internal/ordered"
	"comodo/internal/ui"
)

// RunProbeScript ejecuta src/probe_hardware.py y devuelve su JSON.
//
// Orden del interprete: el venv del proyecto, luego 'uv run --no-project' y
// por ultimo el python del sistema. El script solo usa la libreria estandar.
// Devuelve nil si ninguno funciona.
func RunProbeScript(args ...string) any {
	script := filepath.Join(Root(), "src", "probe_hardware.py")
	if !exists(script) {
		ui.Error("No se encontro el script de deteccion: " + script)
		return nil
	}

	type candidate struct {
		exe  string
		args []string
	}
	var candidates []candidate
	withScript := append([]string{script}, args...)
	if py := FindPythonInVenv(); py != "" {
		candidates = append(candidates, candidate{py, withScript})
	}
	if uv := FindUv(); uv != "" {
		candidates = append(candidates, candidate{uv, append([]string{"run", "--no-project", "python"}, withScript...)})
	}
	if py, err := exec.LookPath("python"); err == nil {
		candidates = append(candidates, candidate{py, withScript})
	}

	var lastError string
	for _, c := range candidates {
		cmd := exec.Command(c.exe, c.args...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			// stderr se conserva y se reporta si todo falla: silenciarlo
			// ocultaba la causa real de una deteccion fallida.
			lastError = strings.TrimSpace(stdout.String() + "\n" + stderr.String())
			if lastError == "" {
				lastError = err.Error()
			}
			continue
		}
		text := strings.TrimSpace(stdout.String())
		if text == "" {
			continue
		}
		v, err := ordered.Parse([]byte(text))
		if err != nil {
			lastError = err.Error()
			continue
		}
		return v
	}

	if lastError != "" {
		ui.Info("Ultimo error del sondeo: " + lastError)
	}
	return nil
}

// probeAccelerators reevalua la tabla del proyecto con el vendor y el
// computo guardados. Devuelve nil si no se pudo.
func probeAccelerators(cfg *ordered.Object) []*ordered.Object {
	hw := cfg.Obj("hardware")
	vendor := hw.Str("vendor")
	if vendor == "" {
		vendor = "UNKNOWN"
	}
	v := RunProbeScript("--accelerators", vendor, hw.Str("cuda_compute"))
	if v == nil {
		return nil
	}
	list := ordered.Objects(v)
	if list == nil {
		list = []*ordered.Object{}
	}
	return list
}

// SyncAcceleratorRegistry pone al dia el registro guardado con la tabla
// ACCELERATORS del proyecto, sin volver a sondear el hardware.
//
// Fusiona: las claves existentes conservan su 'enabled' (puede haberlo
// cambiado el usuario), las nuevas entran con lo que decide el hardware y
// las que ya no estan se descartan. Devuelve si la configuracion cambio.
func SyncAcceleratorRegistry(cfg *ordered.Object) bool {
	fresh := probeAccelerators(cfg)
	if fresh == nil {
		ui.Warn("No se pudo releer el registro de aceleradores; se usa el guardado.")
		return false
	}

	previous := ordered.Objects(cfg.Value("accelerators"))
	find := func(list []*ordered.Object, key string) *ordered.Object {
		for _, a := range list {
			if strings.EqualFold(a.Str("key"), key) {
				return a
			}
		}
		return nil
	}

	var added, removed []string
	merged := []any{}
	for _, entry := range fresh {
		if prev := find(previous, entry.Str("key")); prev != nil {
			entry.Set("enabled", prev.Bool("enabled"))
		} else {
			added = append(added, entry.Str("key"))
		}
		merged = append(merged, entry)
	}
	for _, p := range previous {
		if find(fresh, p.Str("key")) == nil {
			removed = append(removed, p.Str("key"))
		}
	}

	changed := len(added) > 0 || len(removed) > 0 || len(merged) != len(previous)
	cfg.Set("accelerators", merged)

	if len(added) > 0 {
		ui.Info("Aceleradores nuevos en el registro: " + strings.Join(added, ", "))
	}
	if len(removed) > 0 {
		ui.Info("Aceleradores retirados del registro: " + strings.Join(removed, ", "))
	}
	return changed
}

// HardwareProbe detecta la GPU y guarda el perfil, salvo con showOnly.
func HardwareProbe(showOnly bool) *ordered.Object {
	ui.StepHeader("Deteccion de hardware (probe)")

	r, _ := RunProbeScript().(*ordered.Object)
	if r == nil {
		// Inventar una GPU seria peor que fallar: el resto del gestor tomaria
		// decisiones de instalacion sobre hardware inexistente.
		ui.Error("No se pudo detectar el hardware.")
		ui.Info("Comprueba que 'uv' o 'python' esten disponibles y reintenta.")
		return nil
	}

	ui.Section("Hardware detectado")
	ui.KeyVal("Fabricante", fv(r.Value("vendor")))
	ui.KeyVal("Modelo", fv(r.Value("model")))
	vram := "no determinada"
	if r.Bool("vram_gb") {
		vram = r.Str("vram_gb") + " GB"
	}
	ui.KeyVal("VRAM", vram)
	ui.KeyVal("Arquitectura", fv(r.Value("arch")))
	compute := "no determinado"
	if r.Bool("cuda_compute") {
		compute = "sm_" + r.Str("cuda_compute")
	}
	ui.KeyVal("Compute", compute)
	ui.KeyVal("Driver", fv(r.Value("driver")))
	ui.KeyVal("Fuente", fv(r.Value("detection_source")))

	ui.Section("Configuracion recomendada")
	ui.KeyVal("Acelerador", fv(r.Value("accelerator")))
	ui.KeyVal("CUDA", FormatValue(r.Value("cuda_version"), "no aplica"))
	ui.KeyVal("Indice PyTorch", fv(r.Value("torch_index_url")))
	accels := ordered.Objects(r.Value("accelerators"))
	for _, a := range accels {
		estado := "no"
		if a.Bool("enabled") {
			estado = "si"
		}
		ui.KeyVal(a.Str("key"), estado+" ("+a.Str("reason")+")")
	}
	mode := "normal"
	if r.Bool("lowvram") {
		mode = "lowvram"
	}
	ui.KeyVal("Modo VRAM", mode)
	ui.KeyVal("Perfil", fv(r.Value("profile")))

	if warnings := r.List("warnings"); len(warnings) > 0 {
		ui.Println("")
		for _, w := range warnings {
			ui.Warn(ordered.Str(w))
		}
	}

	level := ui.LevelWarning
	if r.Bool("supported") {
		level = ui.LevelSuccess
	}
	ui.Banner(r.Str("summary"), level)

	if showOnly {
		ui.Info("--show: no se modifico etc/config.json.")
		return r
	}

	cfg := LoadConfig()
	hw, inst, rt := cfg.Obj("hardware"), cfg.Obj("install"), cfg.Obj("runtime")
	for _, k := range []string{"vendor", "model", "vram_gb", "cuda_compute", "arch",
		"profile", "accelerator", "detection_source"} {
		hw.Set(k, r.Value(k))
	}
	inst.Set("cuda_version", r.Value("cuda_version"))
	inst.Set("torch_index_url", r.Value("torch_index_url"))

	// El registro completo se guarda tal cual: lo consumen provision apply,
	// upgrade, doctor y start, sin una segunda lista escrita en el gestor.
	list := []any{}
	for _, a := range accels {
		list = append(list, a)
	}
	cfg.Set("accelerators", list)

	rt.Set("lowvram", r.Bool("lowvram"))
	rt.Set("highvram", r.Bool("highvram"))
	rt.Set("preview_method", r.Value("preview_method"))

	// Los aceleradores con flag de arranque llevan un interruptor de runtime,
	// para poder desactivarlos sin desinstalarlos.
	for _, a := range accels {
		if a.Bool("runtime_flag") {
			rt.Set(a.Str("key"), a.Bool("enabled"))
		}
	}

	SaveConfig(cfg)
	ui.Success("Perfil guardado en etc/config.json.")
	return r
}
