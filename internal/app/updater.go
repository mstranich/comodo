package app

import (
	"path/filepath"
	"strings"

	"comodo/internal/ordered"
	"comodo/internal/ui"
)

// updateGitRepo hace 'git pull --ff-only': con cambios locales es mejor
// avisar que fusionar a ciegas en el repo del usuario.
func updateGitRepo(gitExe, path, label string) bool {
	if !RunOK(gitExe, "-C", path, "pull", "--ff-only") {
		ui.Warn(label + " no se pudo actualizar (cambios locales o divergencia).")
		return false
	}
	ui.Success(label + " actualizado.")
	return true
}

// Upgrade actualiza ComfyUI, los nodos y la capa gestionada.
func Upgrade(coreOnly, nodesOnly bool) bool {
	root := Root()
	cfg := LoadConfig()
	gitExe, uvExe, pyExe := FindGit(), FindUv(), FindPythonInVenv()

	if gitExe == "" {
		ui.Error("No se encontro Git.")
		return false
	}
	if pyExe == "" {
		ui.Error("No existe el entorno virtual. Ejecuta primero: .\\comodo.ps1 provision apply")
		return false
	}

	comfyDir := filepath.Join(root, cfg.Obj("install").Str("install_dir"))
	failures := 0

	// --- 1. Nucleo ---
	if !nodesOnly {
		if exists(filepath.Join(comfyDir, ".git")) {
			ui.StepHeader("Actualizando ComfyUI")
			if !updateGitRepo(gitExe, comfyDir, "ComfyUI") {
				failures++
			}
			req := filepath.Join(comfyDir, "requirements.txt")
			if uvExe != "" && exists(req) {
				ui.Info("Sincronizando dependencias del nucleo...")
				if !UvPip(uvExe, pyExe, "install", "-r", req) {
					ui.Warn("Fallaron dependencias del nucleo.")
					failures++
				}
			}
		} else {
			ui.Warn("ComfyUI no es un repositorio Git; se omite su actualizacion.")
		}
	}

	// --- 2. Nodos ---
	if !coreOnly {
		ui.StepHeader("Actualizando nodos personalizados")
		nodesDir := filepath.Join(comfyDir, "custom_nodes")
		if !exists(nodesDir) {
			ui.Info("No hay directorio custom_nodes.")
		} else {
			var gitNodes []string
			for _, d := range dirEntries(nodesDir) {
				if exists(filepath.Join(nodesDir, d, ".git")) {
					gitNodes = append(gitNodes, d)
				}
			}
			if len(gitNodes) == 0 {
				ui.Info("No hay nodos con repositorio Git.")
			}
			for _, name := range gitNodes {
				path := filepath.Join(nodesDir, name)
				if !updateGitRepo(gitExe, path, name) {
					failures++
					continue
				}
				req := filepath.Join(path, "requirements.txt")
				if uvExe != "" && exists(req) {
					if !UvPip(uvExe, pyExe, "install", "-r", req) {
						ui.Warn("Fallaron dependencias de " + name + ".")
						failures++
					}
				}
			}
		}
	}

	// --- 3. Capa gestionada ---
	// Se re-sincroniza contra uv.lock en lugar de 'pip install --upgrade':
	// subir de version es un cambio deliberado del lock, no un efecto
	// secundario de actualizar ComfyUI.
	if uvExe != "" && !nodesOnly {
		ui.StepHeader("Re-sincronizando la capa gestionada (uv.lock)")
		var torchExtra string
		if strings.EqualFold(cfg.Obj("hardware").Str("accelerator"), "cuda") {
			torchExtra = TorchExtra(cfg.Obj("install").Str("cuda_version"), false)
		} else {
			torchExtra = TorchExtra("", true)
		}
		if torchExtra == "" {
			ui.Warn("Sin objetivo de PyTorch valido; se omite. Ejecuta 'probe'.")
		} else {
			extras := []string{torchExtra}
			for _, a := range ordered.Objects(cfg.Value("accelerators")) {
				if a.Bool("enabled") {
					extras = append(extras, a.Str("extra"))
				}
			}
			args := []string{"sync", "--locked", "--inexact", "--project", root}
			for _, e := range extras {
				args = append(args, "--extra", e)
			}
			ui.Info("Extras: " + strings.Join(extras, ", "))
			if !RunOK(uvExe, args...) {
				ui.Warn("Fallo 'uv sync'. Si editaste pyproject.toml, ejecuta: uv lock")
				failures++
			} else {
				ui.Success("Capa gestionada al dia con uv.lock.")
				ui.Info("Para subir de version: uv lock --upgrade-package <nombre>")
			}
		}
	}

	ui.Println("")
	if failures == 0 {
		ui.Banner("[OK] Actualizacion completada.", ui.LevelSuccess)
		return true
	}
	ui.Banner("Actualizacion terminada con "+itoa(failures)+" incidencia(s). Revisa los avisos.", ui.LevelWarning)
	return false
}
