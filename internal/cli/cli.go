// Package cli interpreta la linea de comandos y despacha a internal/app.
//
// Reproduce la gramatica que tenia comodo.ps1: un comando con alias, un
// subcomando opcional y flags con la forma --nombre o -nombre, sin
// distinguir mayusculas.
package cli

import (
	"regexp"
	"strconv"
	"strings"

	"comodo/internal/app"
	"comodo/internal/ui"
)

// Codigos de salida: 0 exito, 1 fallo de la operacion, 2 uso incorrecto.
const (
	ExitOK    = 0
	ExitFail  = 1
	ExitUsage = 2
)

type usageError struct{}

func (usageError) Error() string { return "uso incorrecto" }

// args envuelve la lista de argumentos que sigue al comando.
type args []string

// flag busca un flag admitiendo --nombre y -nombre.
func (a args) flag(names ...string) bool {
	for _, n := range names {
		for _, s := range a {
			if strings.EqualFold(s, "--"+n) || strings.EqualFold(s, "-"+n) {
				return true
			}
		}
	}
	return false
}

// option devuelve el valor que sigue a --nombre / -nombre, o "".
func (a args) option(name string) string {
	for i, s := range a {
		if strings.EqualFold(s, "--"+name) || strings.EqualFold(s, "-"+name) {
			if i+1 < len(a) {
				return a[i+1]
			}
			ui.Error("La opcion '--" + name + "' requiere un valor.")
			return ""
		}
	}
	return ""
}

func (a args) at(i int) string {
	if i < len(a) {
		return a[i]
	}
	return ""
}

// sub devuelve el subcomando en minusculas, o el valor por defecto.
func (a args) sub(def string) string {
	if len(a) > 0 {
		return strings.ToLower(a[0])
	}
	return def
}

// Command es una entrada de la tabla de comandos.
type Command struct {
	Pattern string // alternativas separadas por '|'
	Run     func(a args) (bool, error)
}

func match(pattern, s string) bool {
	return regexp.MustCompile(`^(` + pattern + `)$`).MatchString(s)
}

var kvPattern = regexp.MustCompile(`^([^=]+)=(.*)$`)

// splitKeyValue admite 'clave valor' y 'clave=valor'. Mezclar ambas es
// ambiguo y se rechaza.
func splitKeyValue(first, second string) (key, value string, ok bool) {
	if m := kvPattern.FindStringSubmatch(first); m != nil {
		if second != "" {
			ui.Error("No mezcles 'clave=valor' con un valor suelto: '" + first + "' y '" + second + "'.")
			ui.Info("Usa una de las dos formas, no ambas.")
			return "", "", false
		}
		return m[1], m[2], true
	}
	return first, second, true
}

func usage(msg string) (bool, error) {
	ui.Error(msg)
	return false, usageError{}
}

func provisioning(a args) bool {
	return app.Setup(app.SetupOptions{
		Force:             a.flag("force"),
		CudaVersion:       a.option("cuda"),
		SkipOptimizations: a.flag("skip-opt", "skip-optimizations"),
		SkipNodes:         a.flag("skip-nodes"),
		AllowCPU:          a.flag("allow-cpu", "cpu"),
	})
}

func provisionReset(a args) bool {
	return app.Reset(app.ResetOptions{
		Force:      a.flag("force", "y", "f"),
		KeepConfig: a.flag("keep-config"),
		KeepModels: a.flag("keep-models"),
		KeepNodes:  a.flag("keep-nodes"),
	})
}

func runStart(a args) (bool, error) {
	listen := a.option("listen")
	port := 0
	if raw := a.option("port"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 65535 {
			return usage("Puerto invalido: '" + raw + "'. Debe ser un entero entre 1 y 65535.")
		}
		port = n
	}

	// Lo que no sea un flag conocido ni el valor de una opcion se reenvia a
	// main.py tal cual.
	known := []string{"--lowvram", "-lowvram", "--highvram", "-highvram", "--no-sage", "-no-sage"}
	var extra []string
	for i := 0; i < len(a); i++ {
		s := a[i]
		if inFold(s, "--listen", "-listen", "--port", "-port") {
			i++
			continue
		}
		if inFold(s, known...) {
			continue
		}
		extra = append(extra, s)
	}

	// --no-sage se traduce a la clave del registro.
	var disable []string
	if a.flag("no-sage") {
		disable = append(disable, "sage_attention")
	}
	return app.Start(app.StartOptions{
		LowVRAM:             a.flag("lowvram"),
		HighVRAM:            a.flag("highvram"),
		DisableAccelerators: disable,
		Listen:              listen,
		Port:                port,
		ExtraArgs:           extra,
	}), nil
}

func inFold(s string, list ...string) bool {
	for _, e := range list {
		if strings.EqualFold(s, e) {
			return true
		}
	}
	return false
}

// settings implementa 'flag' y 'provision', que comparten logica y se
// distinguen por el espacio de claves que validan.
func settings(scope string) func(a args) (bool, error) {
	return func(a args) (bool, error) {
		sub := a.sub("list")
		switch {
		case match("list|ls|show", sub):
			return app.ShowSettingScope(scope), nil
		case match("apply", sub):
			if scope != "provision" {
				return usage("'apply' solo existe en 'provision'.")
			}
			return provisioning(a), nil
		case match("reset", sub):
			if scope != "provision" {
				return usage("'reset' solo existe en 'provision'.")
			}
			return provisionReset(a), nil
		case match("set", sub):
			if len(a) < 2 {
				return usage("Uso: .\\comodo.ps1 " + scope + " set <clave> [valor]  (o clave=valor)")
			}
			k, v, ok := splitKeyValue(a[1], a.at(2))
			if !ok {
				return false, usageError{}
			}
			return app.SetConfigProperty(k, v, scope), nil
		case match("unset", sub):
			if len(a) < 2 {
				return usage("Uso: .\\comodo.ps1 " + scope + " unset <clave>")
			}
			return app.ResetConfigProperty(a[1], scope), nil
		}
		extra := ""
		if scope == "provision" {
			extra = ", apply, reset"
		}
		return usage("Subcomando no reconocido: '" + sub + "'. Usa: list, set, unset" + extra + ".")
	}
}

func manager(a args) (bool, error) {
	sub := a.sub("list")
	switch {
	case match("list|ls|show", sub):
		return app.ShowManagerConfig(), nil
	case match("set", sub):
		if len(a) < 2 {
			return usage("Uso: .\\comodo.ps1 manager set <clave> <valor>  (o clave=valor)")
		}
		k, v, ok := splitKeyValue(a[1], a.at(2))
		if !ok {
			return false, usageError{}
		}
		if v == "" {
			return usage("'manager set' necesita un valor: <clave> <valor> o clave=valor.")
		}
		return app.SetManagerSetting(k, v), nil
	case match("unset", sub):
		if len(a) < 2 {
			return usage("Uso: .\\comodo.ps1 manager unset <clave>")
		}
		return app.ResetManagerSetting(a[1]), nil
	}
	return usage("Subcomando no reconocido: '" + sub + "'. Usa: list, set, unset.")
}

func nodes(a args) (bool, error) {
	sub := a.sub("list")
	switch {
	case match("list|ls", sub):
		return app.ShowCustomNodesList(), nil
	case match("add|clone|install", sub):
		if len(a) < 2 {
			return usage("Uso: .\\comodo.ps1 custom-nodes add <url_git> [nombre]")
		}
		name := ""
		if len(a) > 2 && !strings.HasPrefix(a[2], "-") {
			name = a[2]
		}
		return app.AddCustomNode(a[1], name), nil
	case match("remove|rm|delete", sub):
		if len(a) < 2 {
			return usage("Uso: .\\comodo.ps1 custom-nodes remove <nombre>")
		}
		return app.RemoveCustomNode(a[1], a.flag("force", "f")), nil
	}
	return usage("Subcomando no reconocido: '" + sub + "'. Usa: list, add, remove.")
}

func accelerators(a args) (bool, error) {
	sub := a.sub("list")
	switch {
	case match("list|ls", sub):
		return app.ShowAcceleratorList(), nil
	case match("enable|on|add", sub):
		if len(a) < 2 {
			return usage("Uso: .\\comodo.ps1 accel enable <clave>")
		}
		return app.SetAcceleratorEnabled(a[1], true), nil
	case match("disable|off|remove|rm", sub):
		if len(a) < 2 {
			return usage("Uso: .\\comodo.ps1 accel disable <clave>")
		}
		return app.SetAcceleratorEnabled(a[1], false), nil
	}
	return usage("Subcomando no reconocido: '" + sub + "'. Usa: list, enable, disable.")
}

func modelsCmd(a args) (bool, error) {
	sub := a.sub("")
	switch {
	case match("get|download|dl", sub):
		// La referencia es el primer argumento que no es opcion ni su valor.
		var ref string
		for i := 1; i < len(a); i++ {
			if inFold(a[i], "--type", "-type", "--variant", "-variant", "--name", "-name") {
				i++
				continue
			}
			if ref == "" {
				ref = a[i]
			}
		}
		if ref == "" {
			return usage("Uso: .\\comodo.ps1 models get <url|civitai:ID[@version]|hf:org/repo[/ruta]> [--type <carpeta>] [--variant <texto>] [--name <archivo>]")
		}
		return app.ModelsGet(ref, app.GetOptions{
			Type:    a.option("type"),
			Variant: a.option("variant"),
			Name:    a.option("name"),
		}), nil
	case match("list|ls|show", sub) || sub == "":
		return app.ModelsList(), nil
	case match("update|upgrade", sub):
		return app.ModelsUpdate(a.positional(1), a.flag("check"), a.flag("yes", "y")), nil
	case match("scan", sub):
		return app.ModelsScan(), nil
	case match("remove|rm|delete", sub):
		name := a.positional(1)
		if name == "" {
			return usage("Uso: .\\comodo.ps1 models remove <nombre>")
		}
		return app.ModelsRemove(name, a.flag("force", "f")), nil
	}
	return usage("Subcomando no reconocido: '" + sub + "'. Usa: list, get, update, scan, remove.")
}

// positional devuelve el primer argumento desde i que no es un flag.
func (a args) positional(i int) string {
	for ; i < len(a); i++ {
		if !strings.HasPrefix(a[i], "-") {
			return a[i]
		}
	}
	return ""
}

// Commands es la tabla de comandos, en el orden en que se prueban.
var Commands = []Command{
	{"pre-requisites|prereqs|check", func(a args) (bool, error) {
		return app.PreRequisites(a.flag("dry", "dryrun")), nil
	}},
	{"probe|detect|hardware", func(a args) (bool, error) {
		return app.HardwareProbe(a.flag("show")) != nil, nil
	}},
	{"start|run", runStart},
	{"flag|flags", settings("flag")},
	{"provision|prov", settings("provision")},
	// Atajo para la accion mas frecuente.
	{"install", func(a args) (bool, error) { return provisioning(a), nil }},
	{"manager|mgr", manager},
	{"custom-nodes|custom-node|nodes|node", nodes},
	{"accelerators|accelerator|accel", accelerators},
	{"models|model", modelsCmd},
	{"config|get", func(args) (bool, error) { app.ShowConfig(); return true, nil }},
	{"upgrade|update", func(a args) (bool, error) {
		return app.Upgrade(a.flag("core-only"), a.flag("nodes-only")), nil
	}},
	{"doctor", func(args) (bool, error) { return app.Doctor(), nil }},
	{"reset", func(a args) (bool, error) { return provisionReset(a), nil }},
	{`help|--help|-h|/\?`, func(args) (bool, error) { ShowHelp(); return true, nil }},
}

// Main ejecuta la linea de comandos y devuelve el codigo de salida.
func Main(argv []string) int {
	command := "help"
	if len(argv) > 0 {
		command = argv[0]
		argv = argv[1:]
	}
	name := strings.ToLower(command)
	for _, c := range Commands {
		if !match(c.Pattern, name) {
			continue
		}
		ok, err := c.Run(args(argv))
		if _, isUsage := err.(usageError); isUsage {
			return ExitUsage
		}
		if !ok {
			return ExitFail
		}
		return ExitOK
	}
	ui.Error("Comando desconocido: '" + command + "'")
	ShowHelp()
	return ExitUsage
}

// ShowHelp imprime la ayuda.
func ShowHelp() {
	sep := strings.Repeat("=", 66)
	y := func(s string) string { return "  " + ui.Yellow + " " + s + " " + ui.Reset }
	ui.Println("\n" + ui.Bold + ui.Cyan + sep + "\n Comodo - gestor de ComfyUI (comodo.ps1)\n" + sep + ui.Reset)
	ui.Colored(ui.DarkCyan, "Uso: .\\comodo.ps1 <subcomando> [opciones]\n")
	ui.Println(ui.Bold + "[COMANDOS]" + ui.Reset)
	lines := []string{
		y("pre-requisites") + "(prereqs, check)",
		"      Verifica uv, git y conectividad.",
		"      Opciones: --dry\n",
		y("probe") + "(detect, hardware)",
		"      Detecta la GPU y calcula el perfil optimo para esta maquina.",
		"      Opciones: --show (no guarda cambios)\n",
		y("provision apply") + "(alias: install)",
		"      Clona ComfyUI, crea el venv con uv e instala PyTorch y los",
		"      aceleradores que soporte la GPU detectada.",
		"      Opciones: --force, --cuda <ver>, --skip-opt, --skip-nodes, --allow-cpu\n",
		y("start") + "(run)",
		"      Inicia ComfyUI con la configuracion guardada.",
		"      Opciones: --lowvram, --highvram, --no-sage, --listen <ip>, --port <n>\n",
		"  " + ui.Yellow + " flag <list|set|unset> [clave] [valor]" + ui.Reset,
		"      Ajustes que llegan a main.py: lowvram, highvram, listen,",
		"      port, preview, extra_args, manager, disable_manager_ui,",
		"      legacy_ui.  (etc/config.json)",
		"      Admite 'clave valor' y 'clave=valor'.\n",
		"  " + ui.Yellow + " provision <list|set|unset> [clave] [valor]" + ui.Reset + " (prov)",
		"      Ajustes de aprovisionamiento: cuda, python, install_dir, repo, models_dir.",
		"      Acciones: apply (instalar), reset (limpiar).\n",
		"  " + ui.Yellow + " manager <list|set|unset> [clave] [valor]" + ui.Reset + " (mgr)",
		"      Ajustes de ComfyUI-Manager (su config.ini). Se guardan y",
		"      se reaplican tras cada provision apply, asi un reset no los borra.\n",
		y("config") + "(get)        Muestra la configuracion activa.\n",
		"  " + ui.Yellow + " custom-nodes <list|add|remove>" + ui.Reset + " (nodes)",
		"      Gestiona nodos. Solo ComfyUI-Manager viene preinstalado.\n",
		"  " + ui.Yellow + " accelerators <list|enable|disable>" + ui.Reset + " (accel)",
		"      Gestiona los aceleradores detectados para tu GPU.\n",
		"  " + ui.Yellow + " models <list|get|update|scan|remove>" + ui.Reset + " (model)",
		"      Modelos de Civitai y Hugging Face en la carpeta de models_dir.",
		"      get <url|civitai:ID[@version]|hf:org/repo[/ruta][@rev]>",
		"          --type <carpeta>, --variant <texto>, --name <archivo>",
		"      update [nombre] (--check solo informa, --yes sin preguntar)",
		"      scan  identifica por SHA256 lo que ya hay en la carpeta",
		"      remove <nombre> (--force)",
		"      Tokens en .env: CIVITAI_TOKEN, HF_TOKEN. Ctrl+C pausa; repetir reanuda.\n",
		y("upgrade") + "(update)     Actualiza ComfyUI, nodos y aceleradores.",
		y("doctor") + "              Comprueba el entorno contra el perfil detectado.",
		y("provision reset") + "(alias: reset)",
		"      Limpia .venv, la instalacion y la config local.",
		"      Opciones: --force (-y), --keep-models, --keep-nodes, --keep-config\n",
		ui.Bold + "[EJEMPLOS]" + ui.Reset,
		"  .\\comodo.ps1 pre-requisites --dry",
		"  .\\comodo.ps1 probe",
		"  .\\comodo.ps1 provision apply",
		"  .\\comodo.ps1 start",
		"  .\\comodo.ps1 nodes add https://github.com/user/mi-nodo.git",
		"  .\\comodo.ps1 accel list",
		"  .\\comodo.ps1 accel disable sage",
		"  .\\comodo.ps1 flag set port 8189",
		"  .\\comodo.ps1 flag set legacy_ui=true",
		"  .\\comodo.ps1 provision set cuda 13.0",
		"  .\\comodo.ps1 provision set models_dir D:\\Models",
		"  .\\comodo.ps1 models get \"https://civitai.com/models/12345?modelVersionId=67890\"",
		"  .\\comodo.ps1 models get hf:Comfy-Org/flux2/split_files/vae --variant flux2-vae",
		"  .\\comodo.ps1 manager set allow_git_url_install True\n",
	}
	for _, l := range lines {
		ui.Println(l)
	}
}
