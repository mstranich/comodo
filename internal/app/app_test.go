package app

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"comodo/internal/ordered"
)

func TestSafeChildPath(t *testing.T) {
	parent := t.TempDir()
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"nombre simple", "ComfyUI-GGUF", true},
		{"travesia con barra invertida", `..\..\Windows`, false},
		{"travesia con barra normal", "../../etc", false},
		{"punto", ".", false},
		{"dos puntos", "..", false},
		{"unidad", "C:algo", false},
		{"caracter invalido", "nodo*raro", false},
		{"vacio", "  ", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SafeChildPath(parent, tt.in); got != tt.want {
				t.Errorf("SafeChildPath(%q) = %v, quiero %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestTorchTargets(t *testing.T) {
	// Solo admite versiones que uv.lock cubre.
	if got := strings.Join(SupportedCudaVersions(), ","); got != "12.6,13.0" {
		t.Errorf("versiones soportadas = %s", got)
	}
	// Una version no soportada no se sustituye por otra.
	for _, v := range []string{"12.4", "11.8", "", "13"} {
		if CudaVersionSupported(v) || TorchIndexURL(v, false) != "" || TorchExtra(v, false) != "" {
			t.Errorf("la version %q no deberia estar soportada", v)
		}
	}
	if TorchIndexURL("13.0", false) != "https://download.pytorch.org/whl/cu130" || TorchExtra("13.0", false) != "cu130" {
		t.Error("13.0 mal mapeada")
	}
	if TorchIndexURL("12.6", false) != "https://download.pytorch.org/whl/cu126" || TorchExtra("12.6", false) != "cu126" {
		t.Error("12.6 mal mapeada")
	}
	if TorchIndexURL("", true) != "https://download.pytorch.org/whl/cpu" || TorchExtra("", true) != "cpu" {
		t.Error("la ruta de CPU esta mal")
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMergeDirectoryInto(t *testing.T) {
	setup := func(t *testing.T) (src, dst string) {
		root := t.TempDir()
		src, dst = filepath.Join(root, "clon"), filepath.Join(root, "destino")
		os.MkdirAll(filepath.Join(src, "models", "checkpoints"), 0o755)
		os.MkdirAll(filepath.Join(dst, "models", "checkpoints"), 0o755)
		return
	}
	t.Run("anade lo que falta", func(t *testing.T) {
		src, dst := setup(t)
		write(t, filepath.Join(src, "main.py"), "codigo")
		if !MergeDirectoryInto(src, dst) || !exists(filepath.Join(dst, "main.py")) {
			t.Error("no se anadio main.py")
		}
	})
	// Lo preservado por 'provision reset' gana siempre.
	t.Run("nunca pisa un archivo existente", func(t *testing.T) {
		src, dst := setup(t)
		write(t, filepath.Join(src, "models", "checkpoints", "m.safetensors"), "DEL CLON")
		write(t, filepath.Join(dst, "models", "checkpoints", "m.safetensors"), "DEL USUARIO")
		MergeDirectoryInto(src, dst)
		if got := read(t, filepath.Join(dst, "models", "checkpoints", "m.safetensors")); got != "DEL USUARIO" {
			t.Errorf("se piso el archivo: %q", got)
		}
	})
	t.Run("fusiona directorios de ambos lados", func(t *testing.T) {
		src, dst := setup(t)
		write(t, filepath.Join(src, "models", "checkpoints", "skeleton.txt"), "nuevo")
		write(t, filepath.Join(dst, "models", "checkpoints", "mio.safetensors"), "mio")
		MergeDirectoryInto(src, dst)
		for _, f := range []string{"skeleton.txt", "mio.safetensors"} {
			if !exists(filepath.Join(dst, "models", "checkpoints", f)) {
				t.Errorf("falta %s", f)
			}
		}
	})
}

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	hw := cfg.Obj("hardware")
	for _, k := range []string{"vendor", "model", "vram_gb", "cuda_compute", "arch", "accelerator"} {
		if hw.Value(k) != nil {
			t.Errorf("no deberia asumir hardware: %s = %v", k, hw.Value(k))
		}
	}
	if cfg.Obj("install").Value("cuda_version") != nil {
		t.Error("no deberia fijar una version de CUDA por defecto")
	}
	if len(cfg.List("accelerators")) != 0 || len(cfg.List("custom_nodes")) != 0 {
		t.Error("ni aceleradores ni nodos hasta que probe o el usuario los pidan")
	}
	rt := cfg.Obj("runtime")
	if !rt.Bool("enable_manager") || rt.Bool("disable_manager_ui") || rt.Bool("enable_manager_legacy_ui") {
		t.Error("por defecto solo el Manager esta activo")
	}
	if rt.Str("listen") != "127.0.0.1" {
		t.Error("debe escuchar solo en localhost por defecto")
	}
	for _, e := range OptionalExtras {
		if cfg.Obj("extras").Bool(e.Key) {
			t.Errorf("el extra %q no deberia activarse solo", e.Key)
		}
	}
}

func parseObj(t *testing.T, text string) *ordered.Object {
	t.Helper()
	v, err := ordered.Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return v.(*ordered.Object)
}

func TestNormalize(t *testing.T) {
	t.Run("completa claves ausentes", func(t *testing.T) {
		cfg := parseObj(t, `{"install":{"install_dir":"ComfyUI"}}`)
		Normalize(cfg)
		if cfg.Obj("hardware") == nil || cfg.Obj("runtime").Str("port") != "8188" ||
			!cfg.Obj("runtime").Bool("enable_manager") || !cfg.Has("custom_nodes") {
			t.Error("no se completo el esquema")
		}
		for _, e := range OptionalExtras {
			if !cfg.Obj("extras").Has(e.Key) {
				t.Errorf("falta el extra %q", e.Key)
			}
		}
	})
	t.Run("respeta lo definido", func(t *testing.T) {
		cfg := parseObj(t, `{"runtime":{"port":9999,"listen":"0.0.0.0"}}`)
		Normalize(cfg)
		if cfg.Obj("runtime").Str("port") != "9999" || cfg.Obj("runtime").Str("listen") != "0.0.0.0" {
			t.Error("se pisaron valores del usuario")
		}
	})
	t.Run("migra optimizations", func(t *testing.T) {
		cfg := parseObj(t, `{"optimizations":{"triton":true,"sage_attention":false}}`)
		Normalize(cfg)
		if cfg.Has("optimizations") || !AcceleratorEnabled(cfg, "triton") || AcceleratorEnabled(cfg, "sage_attention") {
			t.Error("migracion incorrecta")
		}
	})
	t.Run("no pisa un registro existente", func(t *testing.T) {
		cfg := parseObj(t, `{"optimizations":{"triton":false},"accelerators":[{"key":"triton","enabled":true}]}`)
		Normalize(cfg)
		if !AcceleratorEnabled(cfg, "triton") {
			t.Error("se piso el registro")
		}
	})
	t.Run("clave ausente es false", func(t *testing.T) {
		cfg := parseObj(t, `{}`)
		Normalize(cfg)
		if AcceleratorEnabled(cfg, "inexistente") {
			t.Error("deberia ser false")
		}
	})
	t.Run("desregistra el Manager clonado", func(t *testing.T) {
		cfg := parseObj(t, `{"custom_nodes":[{"name":"ComfyUI-Manager"},{"name":"otro"}]}`)
		if Normalize(cfg) == "" || len(cfg.List("custom_nodes")) != 1 {
			t.Error("no se desregistro ComfyUI-Manager")
		}
	})
}

func TestFormatValue(t *testing.T) {
	if fv(nil) != "no detectado" || fv("") != "no detectado" || FormatValue(nil, "sin perfil") != "sin perfil" {
		t.Error("texto por defecto incorrecto")
	}
	if fv("NVIDIA") != "NVIDIA" || fv(8188) != "8188" {
		t.Error("valor incorrecto")
	}
}

func TestResolveAcceleratorKey(t *testing.T) {
	reg := parseObj(t, `{"accelerators":[
		{"key":"triton","package":"triton-windows","module":"triton"},
		{"key":"sage_attention","package":"sageattention","module":"sageattention"}]}`)
	tests := map[string]string{
		"sage_attention": "sage_attention",
		"triton-windows": "triton",
		"sageattention":  "sage_attention",
		"sage":           "sage_attention", // prefijo inequivoco
		"inexistente":    "",
	}
	for in, want := range tests {
		if got := ResolveAcceleratorKey(reg, in); got != want {
			t.Errorf("Resolve(%q) = %q, quiero %q", in, got, want)
		}
	}
	if ResolveAcceleratorKey(parseObj(t, `{"accelerators":[]}`), "triton") != "" {
		t.Error("registro vacio")
	}
	ambiguo := parseObj(t, `{"accelerators":[{"key":"sage_attention"},{"key":"sage_other"}]}`)
	if ResolveAcceleratorKey(ambiguo, "sage") != "" {
		t.Error("un prefijo ambiguo no debe elegir uno")
	}
}

func TestSettingScopes(t *testing.T) {
	for _, k := range []string{"manager", "enable-manager", "disable-manager-ui", "legacy_ui", "enable-manager-legacy-ui"} {
		if SettingScope(k) != "flag" {
			t.Errorf("%q deberia ser un flag", k)
		}
	}
	for _, e := range OptionalExtras {
		if SettingScope(e.Key) != "provision" {
			t.Errorf("el extra %q deberia ser de provision", e.Key)
		}
	}
}

func TestOptionalExtrasInPyproject(t *testing.T) {
	toml := read(t, filepath.Join("..", "..", "pyproject.toml"))
	for _, e := range OptionalExtras {
		if !regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(e.Extra) + `\s*=`).MatchString(toml) {
			t.Errorf("falta el extra %q en pyproject.toml", e.Extra)
		}
	}
}

// withRoot apunta el gestor a un directorio temporal con una configuracion.
func withRoot(t *testing.T, config string) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("COMODO_ROOT", root)
	if config != "" {
		write(t, filepath.Join(root, "etc", "config.json"), config)
	}
	return root
}

func capture(t *testing.T, f func()) string {
	t.Helper()
	r, w, _ := os.Pipe()
	old := os.Stdout
	os.Stdout = w
	f()
	w.Close()
	os.Stdout = old
	out, _ := io.ReadAll(r)
	return string(out)
}

var ansi = regexp.MustCompile("\x1b\\[[0-9;]*m")

// Regresion: 'flag list' mostraba alias de 'set' que no existen en el
// archivo. Las vistas deben nombrar las claves reales.
func TestViewLabelsAreRealKeys(t *testing.T) {
	withRoot(t, "")
	def := DefaultConfig()
	label := regexp.MustCompile(`(?m)^  (\S+)\s+ : `)
	for scope, section := range map[string]string{"flag": "runtime", "provision": "install"} {
		out := ansi.ReplaceAllString(capture(t, func() { ShowSettingScope(scope) }), "")
		before, _, _ := strings.Cut(out, "\n\n  (")
		labels := label.FindAllStringSubmatch(before, -1)
		if len(labels) < 4 {
			t.Fatalf("%s: pocas etiquetas: %q", scope, out)
		}
		for _, m := range labels {
			if !def.Obj(section).Has(m[1]) {
				t.Errorf("%s: '%s' no es una clave de %s", scope, m[1], section)
			}
		}
	}
}

func TestSetConfigProperty(t *testing.T) {
	root := withRoot(t, "")
	capture(t, func() {
		if !SetConfigProperty("legacy_ui", "true", "flag") {
			t.Error("legacy_ui")
		}
		SetConfigProperty("disable-manager-ui", "on", "flag")
		SetConfigProperty("lowvram", "", "flag")
		if SetConfigProperty("port", "abc", "flag") || SetConfigProperty("port", "70000", "flag") {
			t.Error("puerto invalido aceptado")
		}
		SetConfigProperty("port", "8189", "flag")
		if SetConfigProperty("cuda", "12.4", "provision") {
			t.Error("CUDA no soportada aceptada")
		}
		if SetConfigProperty("cuda", "13.0", "flag") {
			t.Error("clave del otro espacio aceptada")
		}
	})
	cfg, err := readConfigFile(filepath.Join(root, "etc", "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	rt := cfg.Obj("runtime")
	// Activar disable_manager_ui apaga la UI antigua, que es excluyente.
	if !rt.Bool("disable_manager_ui") || rt.Bool("enable_manager_legacy_ui") {
		t.Error("los flags excluyentes quedaron activos a la vez")
	}
	if !rt.Bool("lowvram") || rt.Bool("highvram") {
		t.Error("lowvram sin valor deberia activarse")
	}
	if rt.Str("port") != "8189" {
		t.Errorf("port = %s", rt.Str("port"))
	}
}

func TestModelsDir(t *testing.T) {
	root := withRoot(t, "")
	store := filepath.Join(t.TempDir(), "Modelos")
	capture(t, func() {
		if SetConfigProperty("models_dir", filepath.Join(root, "ComfyUI", "models"), "provision") {
			t.Error("acepto una carpeta dentro de ComfyUI/")
		}
		if !SetConfigProperty("models", store, "provision") {
			t.Fatal("no acepto una carpeta valida")
		}
	})
	cfg := LoadConfig()
	if ModelsDir(cfg) != store {
		t.Fatalf("models_dir = %q", ModelsDir(cfg))
	}
	yaml := writeModelPaths(cfg)
	text := read(t, yaml)
	if !strings.Contains(text, "base_path: '"+filepath.ToSlash(store)+"'") ||
		!strings.Contains(text, "is_default: true") || !strings.Contains(text, "    loras: loras\n") {
		t.Errorf("yaml incorrecto:\n%s", text)
	}
	if !isDir(filepath.Join(store, "checkpoints")) {
		t.Error("no se crearon las carpetas del almacen")
	}
	capture(t, func() { ResetConfigProperty("models_dir", "provision") })
	if writeModelPaths(LoadConfig()) != "" {
		t.Error("sin models_dir no deberia generarse el yaml")
	}
}

func TestModelsGetNeedsStore(t *testing.T) {
	withRoot(t, "")
	var ok bool
	out := capture(t, func() { ok = ModelsGet("civitai:1", GetOptions{}) })
	if ok || !strings.Contains(out, "models_dir") {
		t.Errorf("sin almacen deberia indicar models_dir: %q", out)
	}
}

func TestIni(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.ini")
	write(t, path, "[default]\r\n# comentario\r\nsecurity_level = normal\r\nfile_logging = True\r\n")
	SetIniValue(path, "security_level", "weak")
	SetIniValue(path, "nueva", "1")
	got := read(t, path)
	want := "[default]\r\n# comentario\r\nsecurity_level = weak\r\nfile_logging = True\r\nnueva = 1\r\n"
	if got != want {
		t.Errorf("ini reescrito:\n%q\nquiero\n%q", got, want)
	}
	entries := ReadIni(path)
	if v, _ := iniLookup(entries, "SECURITY_LEVEL"); v != "weak" || len(entries) != 3 {
		t.Errorf("lectura incorrecta: %+v", entries)
	}
}

func TestVersionLess(t *testing.T) {
	tests := []struct {
		a, b     string
		less, ok bool
	}{
		{"12.6", "13.0", true, true},
		{"13.0", "13.0", false, true},
		{"13.1", "13.0", false, true},
		{"13", "13.0", false, false},
		{"abc", "13.0", false, false},
	}
	for _, tt := range tests {
		if less, ok := versionLess(tt.a, tt.b); less != tt.less || ok != tt.ok {
			t.Errorf("versionLess(%s, %s) = %v, %v", tt.a, tt.b, less, ok)
		}
	}
}
