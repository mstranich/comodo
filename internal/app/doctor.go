package app

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"comodo/internal/ordered"
	"comodo/internal/ui"
)

const doctorScript = `import json, sys

status = {
    "python_version": sys.version.split()[0],
    "torch": None, "cuda_available": False, "cuda_version": None,
    "device_name": None, "vram_gb": None,
    "aimdo": None, "kitchen": None, "manager": None,
    "extras": {},
    "torch_error": None,
    "accelerators": {},
}

# Los modulos a comprobar llegan como argumento: el registro vive en
# src/probe_hardware.py y se propaga por etc/config.json.
_modules = json.loads(sys.argv[1]) if len(sys.argv) > 1 else {}

# comfy-aimdo (DynamicVRAM) y comfy-kitchen llegan pineadas en el
# requirements.txt de ComfyUI.
import importlib.metadata as _md
for _key, _dist in (("aimdo", "comfy-aimdo"), ("kitchen", "comfy-kitchen"),
                    ("manager", "comfyui-manager")):
    try:
        status[_key] = _md.version(_dist)
    except Exception:
        pass

try:
    import torch
    status["torch"] = torch.__version__
    status["cuda_version"] = torch.version.cuda
    status["cuda_available"] = torch.cuda.is_available()
    if status["cuda_available"]:
        status["device_name"] = torch.cuda.get_device_name(0)
        props = torch.cuda.get_device_properties(0)
        status["vram_gb"] = round(props.total_memory / (1024 ** 3), 2)
except Exception as exc:
    status["torch_error"] = str(exc)

for _key, _dist in json.loads(sys.argv[2] if len(sys.argv) > 2 else "{}").items():
    try:
        status["extras"][_key] = _md.version(_dist)
    except Exception:
        status["extras"][_key] = None

for _key, _mod in _modules.items():
    try:
        _m = __import__(_mod)
        status["accelerators"][_key] = {
            "version": getattr(_m, "__version__", "instalado"), "error": None
        }
    except Exception as exc:
        status["accelerators"][_key] = {"version": None, "error": str(exc)}

print(json.dumps(status))
`

// versionLess compara versiones con puntos, como [version] en PowerShell.
// ok es false si alguna no se puede interpretar.
func versionLess(a, b string) (less, ok bool) {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	if len(pa) < 2 || len(pb) < 2 {
		return false, false
	}
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		var x, y int
		var err error
		if i < len(pa) {
			if x, err = strconv.Atoi(pa[i]); err != nil {
				return false, false
			}
		} else {
			x = -1
		}
		if i < len(pb) {
			if y, err = strconv.Atoi(pb[i]); err != nil {
				return false, false
			}
		} else {
			y = -1
		}
		if x != y {
			return x < y, true
		}
	}
	return false, true
}

// Doctor comprueba el entorno contra el perfil detectado.
func Doctor() bool {
	ui.StepHeader("Diagnostico del entorno (doctor)")
	root := Root()
	cfg := LoadConfig()
	pyExe := VenvPython()
	comfyDir := filepath.Join(root, cfg.Obj("install").Str("install_dir"))

	if !exists(pyExe) {
		ui.Error("No existe el entorno virtual. Ejecuta primero: .\\comodo.ps1 provision apply")
		return false
	}
	ui.Success("Entorno virtual: " + pyExe)

	// Poner al dia el registro, para avisar de un acelerador nuevo.
	if SyncAcceleratorRegistry(cfg) {
		SaveConfig(cfg)
	}

	modules := &ordered.Object{}
	for _, a := range ordered.Objects(cfg.Value("accelerators")) {
		if m := a.Str("module"); m != "" {
			modules.Set(a.Str("key"), m)
		}
	}
	extrasMap := &ordered.Object{}
	for _, e := range OptionalExtras {
		if cfg.Obj("extras").Bool(e.Key) {
			extrasMap.Set(e.Key, e.Package)
		}
	}
	modJSON, _ := ordered.MarshalCompact(modules)
	extJSON, _ := ordered.MarshalCompact(extrasMap)

	cmd := exec.Command(pyExe, "-c", doctorScript, string(modJSON), string(extJSON))
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(out.String() + "\n" + errOut.String())
		if msg == "" {
			msg = err.Error()
		}
		ui.Error("Fallo el diagnostico en Python: " + msg)
		return false
	}
	parsed, err := ordered.Parse(bytes.TrimSpace(out.Bytes()))
	diag, _ := parsed.(*ordered.Object)
	if err != nil || diag == nil {
		ui.Error("Fallo el diagnostico en Python: " + strings.TrimSpace(out.String()))
		return false
	}

	ui.Section("Python & PyTorch")
	ui.KeyVal("Python", fv(diag.Value("python_version")))
	ui.KeyVal("PyTorch", FormatValue(diag.Value("torch"), "no instalado"))
	if e := diag.Str("torch_error"); e != "" {
		ui.Warn("torch: " + e)
	}
	cudaState := "no disponible"
	if diag.Bool("cuda_available") {
		cudaState = "disponible (build CUDA " + diag.Str("cuda_version") + ")"
	}
	ui.KeyVal("CUDA", cudaState)
	if diag.Bool("cuda_available") {
		ui.KeyVal("GPU", fv(diag.Value("device_name")))
		ui.KeyVal("VRAM", diag.Str("vram_gb")+" GB")
	}

	// --- Aceleradores: contra lo que el perfil esperaba ---
	ui.Section("Aceleradores")
	var missing []string
	accels := ordered.Objects(cfg.Value("accelerators"))
	if len(accels) == 0 {
		ui.Colored(ui.Gray, "    (sin registro: ejecuta probe)")
	}
	found := diag.Obj("accelerators")
	for _, a := range accels {
		key := a.Str("key")
		var version string
		if f := found.Obj(key); f != nil {
			version = f.Str("version")
		}
		var estado string
		switch {
		case version != "":
			estado = "OK (v" + version + ")"
		case a.Bool("enabled"):
			estado = "FALTA (esperado por el perfil)"
		default:
			estado = "no aplica (" + a.Str("reason") + ")"
		}
		ui.KeyVal(key, estado)
		if a.Bool("enabled") && version == "" {
			missing = append(missing, key)
		}
	}
	okOr := func(v, prefix, otherwise string) string {
		if v != "" {
			return "OK (" + prefix + v + ")"
		}
		return otherwise
	}
	ui.KeyVal("DynamicVRAM", okOr(diag.Str("aimdo"), "comfy-aimdo v", "no disponible"))
	ui.KeyVal("comfy-kitchen", okOr(diag.Str("kitchen"), "v", "no disponible"))
	ui.KeyVal("ComfyUI-Manager", okOr(diag.Str("manager"), "v", "no instalado"))

	for _, e := range OptionalExtras {
		if !cfg.Obj("extras").Bool(e.Key) {
			continue
		}
		v := diag.Obj("extras").Str(e.Key)
		ui.KeyVal(e.Key, okOr(v, "v", "FALTA (pedido en la configuracion)"))
		if v == "" {
			missing = append(missing, e.Key)
		}
	}

	// comfy-kitchen deshabilita sus backends si el build de CUDA de PyTorch
	// es anterior al objetivo: es un fallo silencioso, solo pierde velocidad.
	target := cfg.Obj("install").Str("cuda_version")
	installed := diag.Str("cuda_version")
	outdated := false
	if target != "" && installed != "" {
		if less, ok := versionLess(installed, target); ok {
			outdated = less
		}
	}
	build := installed
	switch {
	case installed == "":
		build = "desconocido"
	case outdated:
		build = installed + " (el perfil pide " + target + ")"
	}
	ui.KeyVal("Build CUDA", build)

	ui.Section("ComfyUI")
	mainPy := filepath.Join(comfyDir, "main.py")
	code := "falta (ejecuta provision apply)"
	if exists(mainPy) {
		code = "instalado"
	}
	ui.KeyVal("Codigo", code)
	nodesDir := filepath.Join(comfyDir, "custom_nodes")
	if exists(nodesDir) {
		ui.KeyVal("Nodos instalados", itoa(len(listNodeDirs(nodesDir))))
	}

	// --- Veredicto, contra lo que el perfil detectado esperaba ---
	var problems []string
	if diag.Str("torch") == "" {
		problems = append(problems, "PyTorch no esta instalado")
	}
	if strings.EqualFold(cfg.Obj("hardware").Str("accelerator"), "cuda") && !diag.Bool("cuda_available") {
		problems = append(problems, "se detecto una GPU NVIDIA pero PyTorch no ve CUDA")
	}
	for _, k := range missing {
		problems = append(problems, "falta el acelerador '"+k+"'")
	}
	if outdated {
		problems = append(problems, "PyTorch esta compilado contra CUDA "+installed+" pero el perfil pide "+target+
			"; comfy-kitchen deshabilitara sus backends optimizados (reinstala con: provision apply --force)")
	}
	if !exists(mainPy) {
		problems = append(problems, "falta el codigo de ComfyUI")
	}

	ui.Println("")
	if len(problems) == 0 {
		ui.Banner("Entorno coherente con el perfil detectado ("+
			FormatValue(cfg.Obj("hardware").Value("profile"), "sin perfil")+").", ui.LevelSuccess)
		return true
	}
	ui.Banner("Se encontraron "+itoa(len(problems))+" problema(s):", ui.LevelWarning)
	for _, p := range problems {
		ui.Warn(p)
	}
	ui.Info("Reejecuta '.\\comodo.ps1 provision apply' para repararlos.")
	return false
}
