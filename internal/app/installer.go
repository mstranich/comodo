package app

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"comodo/internal/ordered"
	"comodo/internal/ui"
)

// installCustomNodeRepo clona (o reutiliza) un nodo e instala sus dependencias.
func installCustomNodeRepo(node *ordered.Object, nodesDir, gitExe, uvExe, pyExe string) bool {
	name := node.Str("name")
	if !SafeChildPath(nodesDir, name) {
		ui.Error("Nombre de nodo invalido, se omite: '" + name + "'")
		return false
	}
	target := filepath.Join(nodesDir, name)
	if exists(target) {
		ui.Success("Nodo ya presente: " + name)
	} else {
		ui.Info("Clonando " + name + " desde " + node.Str("url") + "...")
		if !RunOK(gitExe, "clone", "--depth", "1", node.Str("url"), target) {
			ui.Error("No se pudo clonar " + name + " desde " + node.Str("url") + ".")
			return false
		}
		ui.Success("Nodo " + name + " clonado.")
	}
	req := filepath.Join(target, "requirements.txt")
	if exists(req) {
		ui.Info("Instalando dependencias de " + name + "...")
		if !UvPip(uvExe, pyExe, "install", "-r", req) {
			ui.Warn("Fallaron dependencias de " + name + ". El nodo puede no cargar.")
			return false
		}
	}
	return true
}

// SetupOptions son las opciones de 'provision apply'.
type SetupOptions struct {
	Force             bool
	CudaVersion       string
	SkipOptimizations bool
	SkipNodes         bool
	AllowCPU          bool
}

const torchCheck = `import torch
print("[torch] " + torch.__version__ + " | CUDA disponible: " + str(torch.cuda.is_available()))
if torch.cuda.is_available():
    print("[torch] GPU: " + torch.cuda.get_device_name(0))
for mod in ("triton", "sageattention"):
    try:
        __import__(mod)
        print("[" + mod + "] OK")
    except Exception as exc:
        print("[" + mod + "] no disponible: " + str(exc))
`

// Setup descarga ComfyUI y aprovisiona el entorno.
func Setup(opt SetupOptions) bool {
	root := Root()
	ui.StepHeader("Aprovisionamiento de ComfyUI (provision apply)")

	// --- 1. Herramientas del sistema ---
	uvExe, gitExe := FindUv(), FindGit()
	if uvExe == "" || gitExe == "" {
		ui.Warn("Faltan herramientas esenciales. Verificando requisitos previos...")
		PreRequisites(false)
		uvExe, gitExe = FindUv(), FindGit()
		if uvExe == "" || gitExe == "" {
			ui.Error("No se puede continuar sin 'uv' y 'git'.")
			return false
		}
	}

	// --- 2. Configuracion (probe automatico si hace falta) ---
	cfgPath := filepath.Join(root, "etc", "config.json")
	cfg := LoadConfig()
	if !exists(cfgPath) || !cfg.Obj("hardware").Bool("vendor") {
		ui.Info("Sin hardware detectado todavia. Ejecutando deteccion automatica...")
		if HardwareProbe(false) == nil {
			ui.Error("La deteccion de hardware fallo. Ejecuta 'probe' manualmente.")
			return false
		}
		cfg = LoadConfig()
	}
	hw, inst := cfg.Obj("hardware"), cfg.Obj("install")

	// --- 3. Resolver el objetivo de PyTorch ---
	if opt.CudaVersion != "" {
		if !CudaVersionSupported(opt.CudaVersion) {
			ui.Error("Version de CUDA no soportada: '" + opt.CudaVersion + "'.")
			ui.Info("Valores validos: " + strings.Join(SupportedCudaVersions(), ", "))
			return false
		}
		inst.Set("cuda_version", opt.CudaVersion)
		inst.Set("torch_index_url", TorchIndexURL(opt.CudaVersion, false))
		SaveConfig(cfg)
		ui.Info("CUDA forzada por linea de comandos: " + opt.CudaVersion)
	}

	isCuda := strings.EqualFold(hw.Str("accelerator"), "cuda")
	var torchExtra string
	if !isCuda {
		ui.Warn("No se detecto una GPU NVIDIA utilizable.")
		ui.Warn("La instalacion usaria PyTorch CPU, que para difusion es extremadamente lento.")
		if !opt.AllowCPU {
			ui.Error("Abortado. Si realmente quieres instalar en modo CPU, repite con: provision apply --allow-cpu")
			return false
		}
		ui.Info("Continuando en modo CPU por peticion explicita (--allow-cpu).")
		torchExtra = TorchExtra("", true)
	} else {
		torchExtra = TorchExtra(inst.Str("cuda_version"), false)
		if torchExtra == "" {
			ui.Error("No hay un objetivo de PyTorch valido para CUDA '" + inst.Str("cuda_version") + "'.")
			ui.Info("Ejecuta 'probe' de nuevo o fija uno con: provision apply --cuda <version>")
			return false
		}
	}

	// --- 4. Clonar ComfyUI ---
	comfyDir := filepath.Join(root, inst.Str("install_dir"))
	ui.StepHeader("Paso 1/4: Repositorio de ComfyUI")
	// Se comprueba el codigo, no el directorio: tras un reset con --keep-*
	// la carpeta existe pero solo contiene lo preservado.
	switch {
	case exists(filepath.Join(comfyDir, "main.py")):
		ui.Success("ComfyUI ya presente en: " + comfyDir)
	case !exists(comfyDir):
		ui.Info("Clonando ComfyUI...")
		if !RunOK(gitExe, "clone", inst.Str("comfy_repo"), comfyDir) {
			ui.Error("Fallo al clonar ComfyUI desde " + inst.Str("comfy_repo"))
			return false
		}
		ui.Success("ComfyUI clonado.")
	default:
		// 'git clone' no escribe en un directorio no vacio: se clona aparte
		// y se fusiona sin pisar lo preservado.
		ui.Info("El directorio existe pero no tiene el codigo; clonando y fusionando...")
		tmp := filepath.Join(root, ".comfy-clone-"+time.Now().Format("20060102150405"))
		if !RunOK(gitExe, "clone", inst.Str("comfy_repo"), tmp) {
			ui.Error("Fallo al clonar ComfyUI desde " + inst.Str("comfy_repo"))
			os.RemoveAll(tmp)
			return false
		}
		if !MergeDirectoryInto(tmp, comfyDir) {
			ui.Error("Fallo al fusionar el clon con el contenido preservado.")
			ui.Warn("El clon quedo en: " + tmp)
			return false
		}
		os.RemoveAll(tmp)
		ui.Success("ComfyUI clonado y fusionado con lo preservado.")
	}

	// --- 5. Entorno gestionado por uv ---
	// --locked falla de forma visible si el lock no corresponde a
	// pyproject.toml. --inexact evita que sync borre las dependencias de
	// ComfyUI, que se instalan aparte.
	ui.StepHeader("Paso 2/4: Entorno y PyTorch (uv sync)")
	venvDir := filepath.Join(root, ".venv")
	if opt.Force && exists(venvDir) {
		ui.Info("--force: eliminando el entorno virtual existente...")
		os.RemoveAll(venvDir)
	}

	extras := []string{torchExtra}
	if !opt.SkipOptimizations && isCuda {
		// Una config de una version anterior no conoce los aceleradores
		// anadidos despues; sin este refresco quedarian fuera en silencio.
		if SyncAcceleratorRegistry(cfg) {
			SaveConfig(cfg)
		}
		accels := ordered.Objects(cfg.Value("accelerators"))
		for _, a := range accels {
			if a.Bool("enabled") {
				extras = append(extras, a.Str("extra"))
			}
		}
		if len(accels) == 0 {
			ui.Warn("Sin registro de aceleradores. Ejecuta 'probe' para calcularlo.")
		}
	}
	// Extras opcionales: no dependen del hardware ni de --skip-opt.
	for _, e := range OptionalExtras {
		if cfg.Obj("extras").Bool(e.Key) {
			extras = append(extras, e.Key)
		}
	}

	syncArgs := []string{"sync", "--locked", "--inexact", "--project", root}
	for _, e := range extras {
		syncArgs = append(syncArgs, "--extra", e)
	}
	if pv := inst.Str("python_version"); pv != "" {
		syncArgs = append(syncArgs, "--python", pv)
	}
	ui.Info("Extras: " + strings.Join(extras, ", "))
	if !RunOK(uvExe, syncArgs...) {
		ui.Error("Fallo 'uv sync'.")
		ui.Info("Si editaste pyproject.toml, regenera el lock con: uv lock")
		return false
	}
	ui.Success("Entorno sincronizado con uv.lock.")

	pyExe := filepath.Join(venvDir, "Scripts", "python.exe")
	if !exists(pyExe) {
		ui.Error("No se encontro el interprete del venv en: " + pyExe)
		return false
	}

	// --- 6. Dependencias del nucleo ---
	// Despues del sync a proposito: ComfyUI debe tener la ultima palabra
	// sobre las dependencias compartidas.
	ui.StepHeader("Paso 3/4: Dependencias de ComfyUI")
	req := filepath.Join(comfyDir, "requirements.txt")
	if exists(req) {
		if !UvPip(uvExe, pyExe, "install", "-r", req) {
			ui.Error("Fallaron las dependencias de ComfyUI.")
			return false
		}
		ui.Success("Dependencias de ComfyUI instaladas.")
	} else {
		ui.Warn("No se encontro requirements.txt en " + comfyDir)
	}

	// --- 7. ComfyUI-Manager, con el pin que fija ComfyUI ---
	managerReq := filepath.Join(comfyDir, "manager_requirements.txt")
	if exists(managerReq) {
		ui.Info("Instalando ComfyUI-Manager (pin de ComfyUI)...")
		if UvPip(uvExe, pyExe, "install", "-r", managerReq) {
			ui.Success("ComfyUI-Manager instalado.")
		} else {
			ui.Warn("Fallo la instalacion de ComfyUI-Manager; ComfyUI arrancara sin el.")
		}
	} else {
		ui.Info("Esta version de ComfyUI no declara manager_requirements.txt; se omite.")
	}

	// Un clon antiguo conviviendo con el paquete son dos managers a la vez.
	if exists(filepath.Join(comfyDir, "custom_nodes", "ComfyUI-Manager")) {
		ui.Warn("Queda el ComfyUI-Manager antiguo clonado en custom_nodes.")
		ui.Warn("Conviviendo con el paquete, se cargarian dos managers.")
		ui.Info("Quitalo con: .\\comodo.ps1 nodes remove ComfyUI-Manager")
	}

	// --- 8. Verificacion ---
	if isCuda && !opt.SkipOptimizations {
		ui.Info("Verificando la instalacion...")
		Run("", pyExe, "-c", torchCheck)
	}

	// --- 9. Nodos personalizados ---
	if opt.SkipNodes {
		ui.Info("Nodos omitidos por --skip-nodes.")
	} else {
		ui.StepHeader("Paso 4/4: Nodos personalizados")
		nodesDir := filepath.Join(comfyDir, "custom_nodes")
		_ = os.MkdirAll(nodesDir, 0o755)

		var nodes []*ordered.Object
		for _, n := range ordered.Objects(cfg.Value("custom_nodes")) {
			if n.Bool("enabled") {
				nodes = append(nodes, n)
			}
		}
		if len(nodes) == 0 {
			ui.Info("No hay nodos registrados en etc/config.json.")
		}
		var registered []string
		for _, n := range nodes {
			installCustomNodeRepo(n, nodesDir, gitExe, uvExe, pyExe)
			registered = append(registered, n.Str("name"))
		}

		// Los nodos que ya estan en disco tambien necesitan sus dependencias:
		// tras un reset --keep-nodes el .venv es nuevo, y los instalados
		// desde la UI del Manager nunca llegan al registro.
		var onDisk []os.DirEntry
		for _, d := range listNodeDirs(nodesDir) {
			if !containsFold(registered, d.Name()) {
				onDisk = append(onDisk, d)
			}
		}
		if len(onDisk) > 0 {
			ui.Info("Revisando dependencias de " + itoa(len(onDisk)) + " nodo(s) presentes sin registrar...")
			for _, d := range onDisk {
				req := filepath.Join(nodesDir, d.Name(), "requirements.txt")
				if !exists(req) {
					continue
				}
				ui.Info("Dependencias de " + d.Name() + "...")
				if !UvPip(uvExe, pyExe, "install", "-r", req) {
					ui.Warn("Fallaron las dependencias de " + d.Name() + "; puede no cargar.")
				}
			}
		}
	}

	// Los ajustes del Manager viven en su config.ini, dentro del directorio
	// que 'reset' borra: se reaplican aqui.
	SyncManagerConfig()

	ui.Banner("[OK] ComfyUI aprovisionado.", ui.LevelSuccess)
	ui.KeyVal("GPU", fv(hw.Value("model")))
	ui.KeyVal("Perfil", fv(hw.Value("profile")))
	ui.Info("Inicia el servidor con:")
	ui.Colored(ui.LtYellow, "  .\\comodo.ps1 start\n")
	return true
}
