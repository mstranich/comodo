package app

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"comodo/internal/ordered"
	"comodo/internal/ui"
)

// OptionalExtra es un extra de pyproject.toml que elige el usuario, no el
// hardware. A diferencia de los aceleradores, nada lo activa solo.
type OptionalExtra struct {
	Key     string // clave en etc/config.json y en 'provision set'
	Extra   string // extra de pyproject.toml que instala el paquete
	Package string // nombre de distribucion, para comprobar la version
	Detalle string // que aporta, para la vista
}

// OptionalExtras se recorre en el resto del gestor: anadir uno es una fila
// aqui y un extra en pyproject.toml.
//
// 'mcp' permite pedirle cosas a un agente en lenguaje natural en vez de
// armar el grafo de nodos a mano. Es opcional a proposito.
var OptionalExtras = []OptionalExtra{
	{Key: "mcp", Extra: "mcp", Package: "comfy-mcp",
		Detalle: "controlar ComfyUI en lenguaje natural, sin manejar el grafo de nodos"},
}

func optionalExtra(key string) (OptionalExtra, bool) {
	for _, e := range OptionalExtras {
		if strings.EqualFold(e.Key, key) {
			return e, true
		}
	}
	return OptionalExtra{}, false
}

// ConfigPath devuelve etc/config.json, creando etc/ si falta.
func ConfigPath() string {
	etc := filepath.Join(Root(), "etc")
	_ = os.MkdirAll(etc, 0o755)
	return filepath.Join(etc, "config.json")
}

// DefaultConfig es la configuracion base agnostica: sin hardware asumido.
// Los campos de hardware quedan vacios a proposito; los rellena 'probe'.
func DefaultConfig() *ordered.Object {
	return ordered.New(
		"hardware", ordered.New(
			"vendor", nil,
			"model", nil,
			"vram_gb", nil,
			"cuda_compute", nil,
			"arch", nil,
			"profile", "unknown",
			"accelerator", nil,
			"detection_source", "none",
		),
		"install", ordered.New(
			"method", "uv",
			"cuda_version", nil,
			"torch_index_url", nil,
			"python_version", "3.12",
			"comfy_repo", "https://github.com/comfyanonymous/ComfyUI.git",
			"install_dir", "ComfyUI",
			// Almacen de modelos fuera de ComfyUI/. Vacio: ComfyUI usa solo
			// su propia carpeta models y 'models get' no tiene destino.
			"models_dir", nil,
		),
		// Lo rellena 'probe'. Vacio significa "sin detectar", no "ninguno".
		"accelerators", []any{},
		"extras", defaultExtras(),
		"runtime", ordered.New(
			"lowvram", false,
			"highvram", false,
			"sage_attention", false,
			// ComfyUI 0.37+ trae el Manager apagado: ahora es opt-in.
			"enable_manager", true,
			// Van en un grupo mutuamente excluyente de ComfyUI.
			"disable_manager_ui", false,
			"enable_manager_legacy_ui", false,
			"preview_method", "auto",
			"listen", "127.0.0.1",
			"port", 8188,
			"extra_args", []any{},
		),
		// Sin nodos preinstalados: ComfyUI-Manager es un paquete de PyPI.
		"custom_nodes", []any{},
	)
}

func defaultExtras() *ordered.Object {
	o := &ordered.Object{}
	for _, e := range OptionalExtras {
		o.Set(e.Key, false)
	}
	return o
}

// Normalize garantiza el esquema completo sin tocar lo que el usuario ya
// definio, para que un config.json antiguo o recortado siga sirviendo.
// Devuelve el aviso de una migracion que haya que persistir, o "".
func Normalize(cfg *ordered.Object) string {
	defaults := DefaultConfig()
	for _, section := range []string{"hardware", "install", "runtime"} {
		cfg.SetDefault(section, &ordered.Object{})
		target := cfg.Obj(section)
		if target == nil {
			continue
		}
		def := defaults.Obj(section)
		for _, k := range def.Keys() {
			target.SetDefault(k, def.Value(k))
		}
	}
	cfg.SetDefault("custom_nodes", []any{})
	cfg.SetDefault("accelerators", []any{})

	// Cada extra declarado debe existir, para que uno anadido despues
	// aparezca en instalaciones ya creadas.
	cfg.SetDefault("extras", &ordered.Object{})
	if extras := cfg.Obj("extras"); extras != nil {
		for _, e := range OptionalExtras {
			extras.SetDefault(e.Key, false)
		}
	}

	// Migracion de la seccion 'optimizations', que tenia una propiedad
	// booleana por acelerador: se conserva la eleccion del usuario.
	if cfg.Has("optimizations") {
		if len(cfg.List("accelerators")) == 0 {
			var migrated []any
			if legacy := cfg.Obj("optimizations"); legacy != nil {
				for _, k := range legacy.Keys() {
					migrated = append(migrated, ordered.New(
						"key", k,
						"enabled", legacy.Bool(k),
						"reason", "migrado de optimizations; ejecuta probe para recalcularlo",
					))
				}
			}
			if migrated == nil {
				migrated = []any{}
			}
			cfg.Set("accelerators", migrated)
		}
		cfg.Delete("optimizations")
	}

	// ComfyUI-Manager dejo de ser un nodo que se clona. Si sigue registrado,
	// un aprovisionamiento volveria a clonar el V3 y habria dos managers.
	// Se desregistra; la carpeta en disco no se toca.
	nodes := ordered.Objects(cfg.Value("custom_nodes"))
	kept := []any{}
	removed := false
	for _, n := range nodes {
		if strings.EqualFold(n.Str("name"), "ComfyUI-Manager") {
			removed = true
			continue
		}
		kept = append(kept, n)
	}
	if removed {
		cfg.Set("custom_nodes", kept)
		return "ComfyUI-Manager desregistrado como nodo: ahora se instala como paquete."
	}
	return ""
}

// LoadConfig lee etc/config.json, o la plantilla, o la configuracion base.
func LoadConfig() *ordered.Object {
	path := ConfigPath()
	if exists(path) {
		if cfg, err := readConfigFile(path); err == nil {
			if msg := Normalize(cfg); msg != "" {
				SaveConfig(cfg)
				ui.Info(msg)
			}
			return cfg
		}
		// No sobrescribir a ciegas: preservar el archivo ilegible.
		backup := path + ".corrupt-" + time.Now().Format("20060102-150405") + ".bak"
		if err := os.Rename(path, backup); err != nil {
			ui.Error("etc/config.json ilegible y no se pudo respaldar: " + err.Error())
		} else {
			ui.Warn("etc/config.json ilegible. Respaldado en: " + filepath.Base(backup))
		}
	}

	example := filepath.Join(filepath.Dir(path), "config.example.json")
	if exists(example) {
		if cfg, err := readConfigFile(example); err == nil {
			Normalize(cfg)
			SaveConfig(cfg)
			return cfg
		}
		ui.Warn("No se pudo leer etc/config.example.json. Generando configuracion base.")
	}

	cfg := DefaultConfig()
	SaveConfig(cfg)
	return cfg
}

type errNotObject struct{}

func (errNotObject) Error() string { return "el JSON no es un objeto" }

func readConfigFile(path string) (*ordered.Object, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	v, err := ordered.Parse(data)
	if err != nil {
		return nil, err
	}
	o, ok := v.(*ordered.Object)
	if !ok {
		return nil, errNotObject{}
	}
	return o, nil
}

// SaveConfig escribe etc/config.json.
func SaveConfig(cfg *ordered.Object) {
	data, err := ordered.Marshal(cfg)
	if err == nil {
		// Fin de linea de Windows, como lo escribia ConvertTo-Json. Dentro de
		// las cadenas los saltos van escapados, asi que el reemplazo es seguro.
		text := strings.ReplaceAll(string(data), "\n", "\r\n") + "\r\n"
		err = os.WriteFile(ConfigPath(), []byte(text), 0o644)
	}
	if err != nil {
		ui.Error("No se pudo guardar etc/config.json: " + err.Error())
	}
}

// ResolveAcceleratorKey traduce lo que escribio el usuario a una clave del
// registro: la clave exacta, el paquete o el modulo, o un prefijo inequivoco.
func ResolveAcceleratorKey(cfg *ordered.Object, name string) string {
	needle := strings.ReplaceAll(strings.ToLower(name), "-", "_")
	all := ordered.Objects(cfg.Value("accelerators"))
	if len(all) == 0 {
		return ""
	}
	for _, a := range all {
		if strings.ToLower(a.Str("key")) == needle {
			return a.Str("key")
		}
	}
	for _, a := range all {
		for _, field := range []string{"package", "module"} {
			if a.Has(field) && strings.ReplaceAll(strings.ToLower(a.Str(field)), "-", "_") == needle {
				return a.Str("key")
			}
		}
	}
	var prefix []string
	for _, a := range all {
		if strings.HasPrefix(strings.ToLower(a.Str("key")), needle) {
			prefix = append(prefix, a.Str("key"))
		}
	}
	if len(prefix) == 1 {
		return prefix[0]
	}
	return ""
}

// Accelerator devuelve la entrada del registro con esa clave, o nil.
func Accelerator(cfg *ordered.Object, key string) *ordered.Object {
	for _, a := range ordered.Objects(cfg.Value("accelerators")) {
		if strings.EqualFold(a.Str("key"), key) {
			return a
		}
	}
	return nil
}

// AcceleratorEnabled indica si un acelerador esta habilitado en el perfil.
func AcceleratorEnabled(cfg *ordered.Object, key string) bool {
	a := Accelerator(cfg, key)
	return a != nil && a.Bool("enabled")
}

// Reparto de claves por espacio. 'flag' son argumentos de main.py;
// 'provision' son decisiones de aprovisionamiento.
var (
	flagKeys = []string{
		"lowvram", "low-vram", "highvram", "high-vram",
		"listen", "host", "ip", "port", "puerto",
		"preview", "preview_method", "extra_args", "extraargs",
		"manager", "enable_manager", "enable-manager",
		"disable_manager_ui", "disable-manager-ui",
		"legacy_ui", "legacy-ui",
		"enable_manager_legacy_ui", "enable-manager-legacy-ui",
	}
	provisionKeys = func() []string {
		keys := []string{"cuda", "cuda_version", "python", "python_version",
			"install_dir", "dir", "repo", "comfy_repo", "models_dir", "models"}
		for _, e := range OptionalExtras {
			keys = append(keys, e.Key)
		}
		return keys
	}()
)

func scopeKeys(scope string) []string {
	if scope == "flag" {
		return flagKeys
	}
	return provisionKeys
}

// SettingScope devuelve el espacio ('flag' o 'provision') de una clave, o "".
func SettingScope(key string) string {
	k := strings.ToLower(key)
	if containsFold(flagKeys, k) {
		return "flag"
	}
	if containsFold(provisionKeys, k) {
		return "provision"
	}
	return ""
}

// assertSettingScope verifica que la clave corresponda al espacio invocado;
// si pertenece al otro, indica el comando correcto.
func assertSettingScope(key, scope string, cfg *ordered.Object, verb string) bool {
	k := strings.ToLower(key)
	if ResolveAcceleratorKey(cfg, k) != "" {
		ui.Error("'" + key + "' es un acelerador, no un ajuste de '" + scope + "'.")
		ui.Info("Usa: .\\comodo.ps1 accel <enable|disable> " + k)
		return false
	}
	actual := SettingScope(k)
	if actual == "" {
		ui.Error("Clave no reconocida: '" + key + "'.")
		ui.Info("Validas en '" + scope + "': " + strings.Join(scopeKeys(scope), ", "))
		return false
	}
	if actual != scope {
		ui.Error("'" + key + "' pertenece a '" + actual + "', no a '" + scope + "'.")
		ui.Info("Usa: .\\comodo.ps1 " + actual + " " + verb + " " + k)
		return false
	}
	return true
}

var digits = regexp.MustCompile(`^\d+$`)

// parseSettingValue convierte el texto en bool, entero o cadena.
func parseSettingValue(value string) any {
	switch {
	case value == "":
		return true
	case containsFold([]string{"true", "1", "yes", "on", "si"}, value):
		return true
	case containsFold([]string{"false", "0", "no", "off"}, value):
		return false
	case digits.MatchString(value):
		if n, err := strconv.Atoi(value); err == nil {
			return n
		}
	}
	return value
}

func matchKey(key string, pattern string) bool {
	return regexp.MustCompile(`^(` + pattern + `)$`).MatchString(key)
}

// SetConfigProperty aplica 'flag set' o 'provision set'.
func SetConfigProperty(key, value, scope string) bool {
	cfg := LoadConfig()
	if !assertSettingScope(key, scope, cfg, "set") {
		return false
	}
	k := strings.ToLower(key)
	val := parseSettingValue(value)
	rt := cfg.Obj("runtime")
	inst := cfg.Obj("install")
	b := ordered.Truthy(val)
	s := ordered.Str(val)

	switch {
	case matchKey(k, "lowvram|low-vram"):
		rt.Set("lowvram", b)
		// Mutuamente excluyentes: activar uno apaga el otro.
		if b {
			rt.Set("highvram", false)
		}
		ui.Success("runtime.lowvram = " + rt.Str("lowvram"))
	case matchKey(k, "highvram|high-vram"):
		rt.Set("highvram", b)
		if b {
			rt.Set("lowvram", false)
		}
		ui.Success("runtime.highvram = " + rt.Str("highvram"))
	case matchKey(k, "port|puerto"):
		n, isInt := val.(int)
		if !isInt || n < 1 || n > 65535 {
			ui.Error("Puerto invalido: '" + value + "'. Debe ser un entero entre 1 y 65535.")
			return false
		}
		rt.Set("port", n)
		ui.Success("runtime.port = " + strconv.Itoa(n))
	case matchKey(k, "listen|host|ip"):
		rt.Set("listen", s)
		if s != "127.0.0.1" && s != "::1" {
			ui.Warn("Escuchar fuera de loopback expone ComfyUI a la red, sin autenticacion.")
			ui.Warn("ComfyUI-Manager ademas bloquea la instalacion por URL Git si no es loopback.")
		}
		ui.Success("runtime.listen = " + s)
	case matchKey(k, "manager|enable[-_]manager"):
		rt.Set("enable_manager", b)
		ui.Success("runtime.enable_manager = " + rt.Str("enable_manager"))
	case matchKey(k, "disable[-_]manager[-_]ui"):
		rt.Set("disable_manager_ui", b)
		// ComfyUI los declara mutuamente excluyentes.
		if b {
			rt.Set("enable_manager_legacy_ui", false)
		}
		ui.Success("runtime.disable_manager_ui = " + rt.Str("disable_manager_ui"))
	case matchKey(k, "legacy[-_]ui|enable[-_]manager[-_]legacy[-_]ui"):
		rt.Set("enable_manager_legacy_ui", b)
		if b {
			rt.Set("disable_manager_ui", false)
			// El flag implica --enable-manager en ComfyUI.
			rt.Set("enable_manager", true)
		}
		ui.Success("runtime.enable_manager_legacy_ui = " + rt.Str("enable_manager_legacy_ui"))
	case matchKey(k, "preview|preview_method"):
		valid := []string{"auto", "latent2rgb", "taesd", "none"}
		if !containsFold(valid, s) {
			ui.Error("preview_method invalido: '" + s + "'. Validos: " + strings.Join(valid, ", "))
			return false
		}
		rt.Set("preview_method", s)
		ui.Success("runtime.preview_method = " + s)
	case matchKey(k, "extra_args|extraargs"):
		args := []any{}
		for _, f := range strings.Fields(s) {
			args = append(args, f)
		}
		rt.Set("extra_args", args)
		ui.Success("runtime.extra_args = " + ordered.Str(args))
	case matchKey(k, "cuda|cuda_version"):
		if !CudaVersionSupported(s) {
			ui.Error("Version de CUDA no soportada: '" + s + "'.")
			ui.Info("Valores validos: " + strings.Join(SupportedCudaVersions(), ", "))
			return false
		}
		inst.Set("cuda_version", s)
		inst.Set("torch_index_url", TorchIndexURL(s, false))
		ui.Success("install.cuda_version = " + s + " (" + inst.Str("torch_index_url") + ")")
	case matchKey(k, "python|python_version"):
		inst.Set("python_version", s)
		ui.Success("install.python_version = " + s)
	case matchKey(k, "install_dir|dir"):
		inst.Set("install_dir", s)
		ui.Success("install.install_dir = " + s)
	case matchKey(k, "repo|comfy_repo"):
		inst.Set("comfy_repo", s)
		ui.Success("install.comfy_repo = " + s)
	case matchKey(k, "models_dir|models"):
		dir, ok := validModelsDir(value)
		if !ok {
			return false
		}
		inst.Set("models_dir", dir)
		ui.Success("install.models_dir = " + dir)
		ui.Info("ComfyUI la vera al proximo 'start'; 'models get' descarga ahi.")
	default:
		if _, ok := optionalExtra(k); ok {
			cfg.Obj("extras").Set(k, b)
			ui.Success("extras." + k + " = " + ordered.Str(b))
			ui.Info("Aplica el cambio con: .\\comodo.ps1 provision apply")
		} else {
			ui.Error("Clave sin implementacion: '" + key + "'.")
			return false
		}
	}

	SaveConfig(cfg)
	return true
}

// ResetConfigProperty aplica 'flag unset' o 'provision unset'.
func ResetConfigProperty(key, scope string) bool {
	cfg := LoadConfig()
	def := DefaultConfig()
	k := strings.ToLower(key)
	rt, drt := cfg.Obj("runtime"), def.Obj("runtime")
	inst, dinst := cfg.Obj("install"), def.Obj("install")

	if scope == "flag" && (k == "all" || k == "todo") {
		for _, name := range []string{"lowvram", "highvram", "preview_method", "listen", "port",
			"enable_manager", "disable_manager_ui", "enable_manager_legacy_ui"} {
			rt.Set(name, drt.Value(name))
		}
		rt.Set("extra_args", []any{})
		SaveConfig(cfg)
		ui.Success("Flags restablecidos a sus valores por defecto.")
		return true
	}

	if !assertSettingScope(key, scope, cfg, "unset") {
		return false
	}

	reset := func(o, d *ordered.Object, name string) { o.Set(name, d.Value(name)) }
	switch {
	case matchKey(k, "cuda|cuda_version"):
		// La version de CUDA la decide el hardware, no un valor fijo.
		ui.Info("La version de CUDA la determina el hardware.")
		ui.Info("Ejecuta '.\\comodo.ps1 probe' para recalcularla.")
		return true
	case matchKey(k, "lowvram|low-vram"):
		reset(rt, drt, "lowvram")
	case matchKey(k, "highvram|high-vram"):
		reset(rt, drt, "highvram")
	case matchKey(k, "port|puerto"):
		reset(rt, drt, "port")
	case matchKey(k, "listen|host|ip"):
		reset(rt, drt, "listen")
	case matchKey(k, "preview|preview_method"):
		reset(rt, drt, "preview_method")
	case matchKey(k, "manager|enable[-_]manager"):
		reset(rt, drt, "enable_manager")
	case matchKey(k, "disable[-_]manager[-_]ui"):
		reset(rt, drt, "disable_manager_ui")
	case matchKey(k, "legacy[-_]ui|enable[-_]manager[-_]legacy[-_]ui"):
		reset(rt, drt, "enable_manager_legacy_ui")
	case matchKey(k, "extra_args|extraargs"):
		rt.Set("extra_args", []any{})
	case matchKey(k, "python|python_version"):
		reset(inst, dinst, "python_version")
	case matchKey(k, "install_dir|dir"):
		reset(inst, dinst, "install_dir")
	case matchKey(k, "repo|comfy_repo"):
		reset(inst, dinst, "comfy_repo")
	case matchKey(k, "models_dir|models"):
		// Los modelos no se tocan: solo deja de usarse la carpeta.
		reset(inst, dinst, "models_dir")
	default:
		if _, ok := optionalExtra(k); ok {
			cfg.Obj("extras").Set(k, false)
		} else {
			ui.Error("Clave sin implementacion: '" + key + "'.")
			return false
		}
	}

	SaveConfig(cfg)
	ui.Success("'" + k + "' restablecido a su valor por defecto.")
	return true
}

// FormatValue muestra un texto legible cuando el dato no se detecto.
func FormatValue(v any, unknown string) string {
	if s := ordered.Str(v); s != "" {
		return s
	}
	return unknown
}

func fv(v any) string { return FormatValue(v, "no detectado") }

// ShowSettingScope lista los ajustes de un espacio con su valor actual.
func ShowSettingScope(scope string) bool {
	cfg := LoadConfig()
	rt, inst := cfg.Obj("runtime"), cfg.Obj("install")

	if scope == "flag" {
		ui.StepHeader("Flags de ejecucion (etc/config.json, llegan a main.py)")
		// Se muestran las claves tal y como estan en etc/config.json.
		w := 24
		ui.KeyValW("lowvram", rt.Str("lowvram"), w)
		ui.KeyValW("highvram", rt.Str("highvram"), w)
		ui.KeyValW("listen", fv(rt.Value("listen")), w)
		ui.KeyValW("port", fv(rt.Value("port")), w)
		ui.KeyValW("preview_method", fv(rt.Value("preview_method")), w)
		ui.KeyValW("enable_manager", rt.Str("enable_manager"), w)
		ui.KeyValW("disable_manager_ui", rt.Str("disable_manager_ui"), w)
		ui.KeyValW("enable_manager_legacy_ui", rt.Str("enable_manager_legacy_ui"), w)
		extra := "(ninguno)"
		if len(rt.List("extra_args")) > 0 {
			extra = ordered.Str(rt.List("extra_args"))
		}
		ui.KeyValW("extra_args", extra, w)

		// Lo derivado va entre parentesis para no confundirlo con una clave.
		ui.Println("")
		ui.KeyValW("(modo VRAM)", vramMode(rt.Bool("lowvram"), rt.Bool("highvram")), w)
		ui.Info("'set' acepta alias: manager, legacy_ui, preview, dir...")
	} else {
		ui.StepHeader("Ajustes de aprovisionamiento (etc/config.json)")
		ui.KeyVal("cuda_version", FormatValue(inst.Value("cuda_version"), "sin definir (ejecuta probe)"))
		ui.KeyVal("python_version", fv(inst.Value("python_version")))
		ui.KeyVal("install_dir", fv(inst.Value("install_dir")))
		ui.KeyVal("comfy_repo", fv(inst.Value("comfy_repo")))
		ui.KeyVal("models_dir", FormatValue(inst.Value("models_dir"), "sin definir (solo ComfyUI/models)"))
		ui.Println("")
		ui.KeyVal("(torch_index_url)", FormatValue(inst.Value("torch_index_url"), "sin definir"))

		if len(OptionalExtras) > 0 {
			ui.Colored(ui.DarkCyan, "\n  [Extras opcionales]")
			for _, e := range OptionalExtras {
				estado := "inactivo"
				if cfg.Obj("extras").Bool(e.Key) {
					estado = "activo"
				}
				ui.KeyVal(e.Key, estado+"  ("+e.Detalle+")")
			}
		}
		ui.Info("'set' acepta alias: cuda, python, dir, repo, models.")
	}
	ui.Println("")
	return true
}

func vramMode(low, high bool) string {
	switch {
	case low:
		return "lowvram"
	case high:
		return "highvram"
	}
	return "normal"
}

// ShowConfig muestra la configuracion activa.
func ShowConfig() {
	cfg := LoadConfig()
	hw, inst, rt := cfg.Obj("hardware"), cfg.Obj("install"), cfg.Obj("runtime")
	ui.StepHeader("Configuracion actual (etc/config.json)")

	ui.Section("Hardware")
	ui.KeyVal("Fabricante", fv(hw.Value("vendor")))
	ui.KeyVal("Modelo", fv(hw.Value("model")))
	vram := "no detectada"
	if hw.Bool("vram_gb") {
		vram = hw.Str("vram_gb") + " GB"
	}
	ui.KeyVal("VRAM", vram)
	ui.KeyVal("Arquitectura", fv(hw.Value("arch")))
	compute := "no detectado"
	if hw.Bool("cuda_compute") {
		compute = "sm_" + hw.Str("cuda_compute")
	}
	ui.KeyVal("Compute", compute)
	ui.KeyVal("Perfil", fv(hw.Value("profile")))
	ui.KeyVal("Deteccion", FormatValue(hw.Value("detection_source"), "sin ejecutar probe"))

	ui.Section("Instalacion")
	ui.KeyVal("Metodo", fv(inst.Value("method")))
	ui.KeyVal("CUDA", FormatValue(inst.Value("cuda_version"), "sin definir (ejecuta probe)"))
	ui.KeyVal("Indice PyTorch", FormatValue(inst.Value("torch_index_url"), "sin definir"))
	ui.KeyVal("Python", fv(inst.Value("python_version")))
	ui.KeyVal("Directorio", fv(inst.Value("install_dir")))
	ui.KeyVal("Modelos", FormatValue(inst.Value("models_dir"), "solo ComfyUI/models"))

	ui.Section("Aceleradores")
	accels := ordered.Objects(cfg.Value("accelerators"))
	if len(accels) == 0 {
		ui.Colored(ui.Gray, "    (sin detectar: ejecuta probe)")
	}
	for _, a := range accels {
		estado := "deshabilitado"
		if a.Bool("enabled") {
			estado = "habilitado"
		}
		if r := a.Str("reason"); r != "" {
			estado += " (" + r + ")"
		}
		ui.KeyVal(a.Str("key"), estado)
	}

	ui.Section("Runtime")
	ui.KeyVal("Modo VRAM", vramMode(rt.Bool("lowvram"), rt.Bool("highvram")))
	sage := "inactivo"
	if rt.Bool("sage_attention") {
		sage = "activo (--use-sage-attention)"
	}
	ui.KeyVal("SageAttention", sage)
	ui.KeyVal("Preview", fv(rt.Value("preview_method")))
	ui.KeyVal("Listen", fv(rt.Value("listen")))
	ui.KeyVal("Puerto", fv(rt.Value("port")))

	ui.Section("Nodos registrados")
	nodes := ordered.Objects(cfg.Value("custom_nodes"))
	if len(nodes) == 0 {
		ui.Colored(ui.Gray, "    (ninguno)")
	}
	for _, n := range nodes {
		state := ""
		if !n.Bool("enabled") {
			state = " [deshabilitado]"
		}
		ui.KeyVal(n.Str("name")+state, n.Str("url"))
	}
	ui.Println("")
}
