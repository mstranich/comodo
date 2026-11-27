package app

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"comodo/internal/ordered"
	"comodo/internal/ui"
)

func customNodesDir() string {
	cfg := LoadConfig()
	dir := filepath.Join(Root(), cfg.Obj("install").Str("install_dir"), "custom_nodes")
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

var gitURL = regexp.MustCompile(`(?i)^(https://|git@|ssh://)`)

// ShowCustomNodesList lista los nodos presentes en custom_nodes.
func ShowCustomNodesList() bool {
	ui.StepHeader("Nodos personalizados instalados")
	dir := customNodesDir()
	gitExe := FindGit()
	cfg := LoadConfig()

	items := listNodeDirs(dir)
	if len(items) == 0 {
		ui.Info("No hay nodos instalados en " + dir)
		ui.Info("Anade uno con: .\\comodo.ps1 custom-nodes add <url_git>")
		return true
	}

	var registered []string
	for _, n := range ordered.Objects(cfg.Value("custom_nodes")) {
		registered = append(registered, n.Str("name"))
	}

	for _, item := range items {
		path := filepath.Join(dir, item.Name())
		isGit := exists(filepath.Join(path, ".git"))
		remote := "sin repositorio Git"
		var branch, commit string
		if isGit && gitExe != "" {
			remote, _ = Output(gitExe, "-C", path, "config", "--get", "remote.origin.url")
			if remote == "" {
				remote = "local (sin remoto)"
			}
			branch, _ = Output(gitExe, "-C", path, "rev-parse", "--abbrev-ref", "HEAD")
			commit, _ = Output(gitExe, "-C", path, "rev-parse", "--short", "HEAD")
		}
		badge := ui.Yellow + "[no registrado]" + ui.Reset
		if containsFold(registered, item.Name()) {
			badge = ui.Green + "[registrado]" + ui.Reset
		}
		ui.Println("\n  " + ui.Bold + ui.Yellow + "* " + item.Name() + ui.Reset + " " + badge)
		ui.Println("    " + ui.Gray + "- repo:" + ui.Reset + " " + remote)
		if isGit && branch != "" {
			ui.Println("    " + ui.Gray + "- rama:" + ui.Reset + " " + branch + " (" + commit + ")")
		}
	}
	ui.Println("")
	return true
}

// AddCustomNode clona un nodo, instala sus dependencias y lo registra.
func AddCustomNode(url, name string) bool {
	gitExe, uvExe, pyExe := FindGit(), FindUv(), FindPythonInVenv()
	if gitExe == "" {
		ui.Error("Git no esta disponible.")
		return false
	}
	if !gitURL.MatchString(url) {
		ui.Error("URL no valida: '" + url + "'. Debe empezar por https://, git@ o ssh://")
		return false
	}
	if strings.TrimSpace(name) == "" {
		clean := strings.TrimRight(url, "/")
		clean = strings.TrimSuffix(clean, ".git")
		parts := strings.Split(clean, "/")
		name = parts[len(parts)-1]
	}

	dir := customNodesDir()
	// Validar antes de tocar el disco: el nombre construye una ruta.
	if !SafeChildPath(dir, name) {
		ui.Error("Nombre de nodo no valido: '" + name + "'.")
		ui.Info("Debe ser un nombre de carpeta simple, sin separadores de ruta.")
		return false
	}

	target := filepath.Join(dir, name)
	ui.StepHeader("Anadiendo nodo: " + name)

	if exists(target) {
		ui.Warn("Ya existe: " + target)
		if !ui.Yes(ui.Ask("Actualizarlo con git pull? (s/N)")) {
			ui.Info("Operacion cancelada.")
			return false
		}
		if !RunOK(gitExe, "-C", target, "pull", "--ff-only") {
			ui.Warn("No se pudo actualizar (cambios locales o divergencia).")
		}
	} else {
		ui.Info("Clonando " + url + "...")
		if !RunOK(gitExe, "clone", "--depth", "1", url, target) {
			ui.Error("Fallo al clonar desde " + url)
			return false
		}
		ui.Success("Repositorio clonado.")
	}

	req := filepath.Join(target, "requirements.txt")
	if exists(req) {
		if uvExe == "" || pyExe == "" {
			ui.Warn("El nodo tiene requirements.txt pero falta uv o el venv; instalalo con 'provision apply'.")
		} else {
			ui.Info("Instalando dependencias del nodo...")
			if UvPip(uvExe, pyExe, "install", "-r", req) {
				ui.Success("Dependencias instaladas.")
			} else {
				ui.Warn("Fallaron las dependencias; el nodo puede no cargar.")
			}
		}
	}

	// Registrar para que 'provision apply' lo reconstruya en limpio.
	cfg := LoadConfig()
	found := false
	for _, n := range ordered.Objects(cfg.Value("custom_nodes")) {
		if strings.EqualFold(n.Str("name"), name) {
			found = true
		}
	}
	if !found {
		nodes := append(cfg.List("custom_nodes"), ordered.New("name", name, "url", url, "enabled", true))
		cfg.Set("custom_nodes", nodes)
		SaveConfig(cfg)
		ui.Success("'" + name + "' registrado en etc/config.json.")
	} else {
		ui.Info("'" + name + "' ya estaba registrado.")
	}

	ui.Banner("[OK] Nodo '"+name+"' instalado.", ui.LevelSuccess)
	return true
}

// RemoveCustomNode borra la carpeta del nodo y lo quita del registro.
func RemoveCustomNode(name string, force bool) bool {
	dir := customNodesDir()
	if !SafeChildPath(dir, name) {
		ui.Error("Nombre de nodo no valido: '" + name + "'.")
		ui.Info("Solo se permiten nombres de carpeta simples dentro de custom_nodes.")
		return false
	}
	target := filepath.Join(dir, name)
	ui.StepHeader("Eliminando nodo: " + name)

	if !exists(target) {
		ui.Warn("No existe la carpeta: " + target)
	} else {
		if !force {
			ui.Warn("Se eliminara permanentemente: " + target)
			// Default seguro: solo una afirmacion explicita borra.
			if !ui.Yes(ui.Ask("Confirmas la eliminacion? (s/N)")) {
				ui.Info("Eliminacion cancelada.")
				return false
			}
		}
		if err := os.RemoveAll(target); err != nil {
			ui.Error("No se pudo eliminar " + target + ": " + err.Error())
			return false
		}
		ui.Success("Carpeta eliminada.")
	}

	cfg := LoadConfig()
	before := ordered.Objects(cfg.Value("custom_nodes"))
	kept := []any{}
	for _, n := range before {
		if !strings.EqualFold(n.Str("name"), name) {
			kept = append(kept, n)
		}
	}
	if len(kept) < len(before) {
		cfg.Set("custom_nodes", kept)
		SaveConfig(cfg)
		ui.Success("'" + name + "' eliminado de etc/config.json.")
	}

	ui.Banner("[OK] Nodo '"+name+"' eliminado.", ui.LevelSuccess)
	return true
}
