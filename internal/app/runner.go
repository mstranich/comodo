package app

import (
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"

	"comodo/internal/ordered"
	"comodo/internal/ui"
)

func itoa(n int) string { return strconv.Itoa(n) }

// StartOptions son las opciones de 'start'.
type StartOptions struct {
	LowVRAM, HighVRAM   bool
	DisableAccelerators []string // claves que no pasan su flag en esta ejecucion
	Listen              string
	Port                int
	ExtraArgs           []string
}

// Start lanza ComfyUI con la configuracion guardada.
func Start(opt StartOptions) bool {
	root := Root()
	cfg := LoadConfig()
	hw, rt := cfg.Obj("hardware"), cfg.Obj("runtime")

	comfyDir := filepath.Join(root, cfg.Obj("install").Str("install_dir"))
	mainPy := filepath.Join(comfyDir, "main.py")
	pyExe := VenvPython()

	if !exists(mainPy) {
		ui.Error("No se encontro '" + mainPy + "'. Ejecuta primero: .\\comodo.ps1 provision apply")
		return false
	}
	if !exists(pyExe) {
		ui.Error("No se encontro el entorno virtual. Ejecuta primero: .\\comodo.ps1 provision apply")
		return false
	}

	// --- Modo de memoria ---
	if opt.LowVRAM && opt.HighVRAM {
		ui.Error("--lowvram y --highvram son mutuamente excluyentes.")
		return false
	}
	var useLow, useHigh bool
	switch {
	case opt.LowVRAM:
		useLow = true
	case opt.HighVRAM:
		useHigh = true
	default:
		useLow, useHigh = rt.Bool("lowvram"), rt.Bool("highvram")
		if useLow && useHigh {
			ui.Warn("Config con lowvram y highvram activos a la vez; se usa lowvram.")
			useHigh = false
		}
	}

	// Cada flag de acelerador se pasa solo si el perfil lo tiene habilitado
	// (instalado) Y el interruptor de runtime lo pide: pasar
	// --use-sage-attention sin la libreria aborta ComfyUI.
	var accelFlags, accelActive []string
	for _, a := range ordered.Objects(cfg.Value("accelerators")) {
		if !a.Bool("runtime_flag") || containsFold(opt.DisableAccelerators, a.Str("key")) {
			continue
		}
		wanted := true
		if rt.Has(a.Str("key")) {
			wanted = rt.Bool(a.Str("key"))
		}
		if !wanted {
			continue
		}
		if !a.Bool("enabled") {
			ui.Warn(a.Str("key") + " pedido pero no instalado; se inicia sin el.")
			continue
		}
		accelFlags = append(accelFlags, a.Str("runtime_flag"))
		accelActive = append(accelActive, a.Str("key"))
	}

	listen := opt.Listen
	if listen == "" {
		listen = rt.Str("listen")
	}
	if listen == "" {
		listen = "127.0.0.1"
	}
	port := opt.Port
	if port <= 0 {
		if n, err := strconv.Atoi(rt.Str("port")); err == nil && n > 0 {
			port = n
		} else {
			port = 8188
		}
	}
	preview := rt.Str("preview_method")
	if preview == "" {
		preview = "auto"
	}

	// ComfyUI 0.37+ arranca con el Manager apagado salvo que se pida.
	useManager := rt.Bool("enable_manager")
	noManagerUI := rt.Bool("disable_manager_ui")
	legacyUI := rt.Bool("enable_manager_legacy_ui")
	if noManagerUI && legacyUI {
		ui.Warn("disable_manager_ui y legacy_ui son excluyentes; se usa legacy_ui.")
		noManagerUI = false
	}
	// --enable-manager-legacy-ui implica --enable-manager en ComfyUI.
	if legacyUI {
		useManager = true
	}

	args := []string{mainPy}
	if useManager {
		args = append(args, "--enable-manager")
	}
	if noManagerUI {
		args = append(args, "--disable-manager-ui")
	}
	if legacyUI {
		args = append(args, "--enable-manager-legacy-ui")
	}
	if useLow {
		args = append(args, "--lowvram")
	}
	if useHigh {
		args = append(args, "--highvram")
	}
	args = append(args, accelFlags...)
	args = append(args, "--preview-method", preview, "--listen", listen, "--port", strconv.Itoa(port))
	// El almacen se suma a ComfyUI/models; el yaml del usuario sigue
	// cargandose por su cuenta.
	if yaml := writeModelPaths(cfg); yaml != "" {
		args = append(args, "--extra-model-paths-config", yaml)
	}
	for _, e := range rt.List("extra_args") {
		args = append(args, ordered.Str(e))
	}
	args = append(args, opt.ExtraArgs...)

	gpu := FormatValue(hw.Value("model"), "GPU no detectada")
	if hw.Bool("vram_gb") {
		gpu += " (" + hw.Str("vram_gb") + " GB)"
	}

	ui.StepHeader("Iniciando ComfyUI")
	ui.KeyVal("GPU", gpu)
	ui.KeyVal("Modo VRAM", vramMode(useLow, useHigh))
	active := "ninguno"
	if len(accelActive) > 0 {
		active = strings.Join(accelActive, ", ")
	}
	ui.KeyVal("Aceleradores", active)
	manager := "activo"
	switch {
	case !useManager:
		manager = "inactivo"
	case legacyUI:
		manager = "activo, UI antigua"
	case noManagerUI:
		manager = "activo, sin UI"
	}
	ui.KeyVal("Manager", manager)
	ui.KeyVal("Modelos", FormatValue(ModelsDir(cfg), "solo ComfyUI/models"))
	ui.KeyVal("URL", "http://"+listen+":"+strconv.Itoa(port))
	if listen == "0.0.0.0" {
		ui.Warn("Escuchando en 0.0.0.0: accesible desde toda la red local, sin autenticacion.")
	}
	ui.Banner("==> ComfyUI en ejecucion. Ctrl+C para detener.", ui.LevelSuccess)

	// Ctrl+C lo recibe tambien ComfyUI, que es quien debe cerrarse; el
	// gestor espera su codigo de salida en vez de morir antes.
	signal.Ignore(os.Interrupt)
	defer signal.Reset(os.Interrupt)

	cmd := exec.Command(pyExe, args...)
	cmd.Dir = comfyDir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	code := 0
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			ui.Error(err.Error())
			return false
		}
	}
	if code != 0 {
		ui.Error("ComfyUI termino con codigo " + strconv.Itoa(code) + ".")
		return false
	}
	return true
}
