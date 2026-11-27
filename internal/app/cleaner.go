package app

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"comodo/internal/ui"
)

// dirEntries devuelve los nombres de las subcarpetas de dir.
func dirEntries(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

type process struct {
	ProcessID      int    `json:"ProcessId"`
	CommandLine    string `json:"CommandLine"`
	ExecutablePath string `json:"ExecutablePath"`
}

// pythonProcesses enumera los python.exe con su linea de comandos.
//
// La linea de comandos no la expone ninguna API sencilla de Windows sin leer
// la memoria del proceso, asi que se consulta WMI con Windows PowerShell,
// que viene en todos los Windows.
func pythonProcesses() ([]process, error) {
	query := `@(Get-CimInstance Win32_Process -Filter "Name='python.exe'" | ` +
		`Select-Object ProcessId,CommandLine,ExecutablePath) | ConvertTo-Json -Compress`
	out, err := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", query).Output()
	if err != nil {
		return nil, err
	}
	text := strings.TrimSpace(string(out))
	if text == "" {
		return nil, nil
	}
	var list []process
	if strings.HasPrefix(text, "{") {
		var one process
		if err := json.Unmarshal([]byte(text), &one); err != nil {
			return nil, err
		}
		return []process{one}, nil
	}
	err = json.Unmarshal([]byte(text), &list)
	return list, err
}

func removeWithRetry(path string) {
	if err := os.RemoveAll(path); err != nil && exists(path) {
		time.Sleep(500 * time.Millisecond)
		_ = os.RemoveAll(path)
	}
}

// ResetOptions son las opciones de 'provision reset'.
type ResetOptions struct {
	Force, KeepConfig, KeepModels, KeepNodes bool
}

// Reset limpia el venv, la instalacion y la configuracion local.
func Reset(opt ResetOptions) bool {
	root := Root()
	ui.StepHeader("Restablecimiento y Limpieza Completa (reset / uninstall)")

	venvDir := filepath.Join(root, ".venv")
	cfg := LoadConfig()
	installDir := cfg.Obj("install").Str("install_dir")
	comfyDir := filepath.Join(root, installDir)
	cfgPath := filepath.Join(root, "etc", "config.json")

	if !opt.Force {
		ui.Println("")
		ui.Warn("Esta accion eliminara los siguientes componentes para volver a empezar:")
		if exists(venvDir) {
			ui.Colored(ui.LtYellow, "  - Entorno virtual de Python (.venv)")
		}
		if exists(comfyDir) {
			ui.Colored(ui.LtYellow, "  - Instalacion de ComfyUI (ComfyUI/)")
		}
		if opt.KeepNodes {
			ui.Colored(ui.LtCyan, "  * Los nodos de ComfyUI/custom_nodes seran preservados.")
		} else if exists(filepath.Join(comfyDir, "custom_nodes")) {
			ui.Colored(ui.LtYellow, "  - Nodos personalizados (ComfyUI/custom_nodes)")
		}
		if !opt.KeepConfig && exists(cfgPath) {
			ui.Colored(ui.LtYellow, "  - Archivo de configuracion local (etc/config.json)")
		}
		if opt.KeepModels {
			ui.Colored(ui.LtCyan, "  * Modelos en ComfyUI/models seran preservados.")
		}
		ui.Println("")
		if !ui.Yes(ui.Ask("Estas seguro de que deseas continuar con el restablecimiento? (s/N)")) {
			ui.Info("Operacion cancelada por el usuario.")
			return false
		}
	}

	// 1. Detener procesos de ComfyUI. No basta con la ruta del ejecutable:
	// .venv\Scripts\python.exe es un trampolin de uv y el proceso real corre
	// bajo el interprete base. Se busca en la linea de comandos.
	ui.Info("Comprobando procesos en ejecucion...")
	if procs, err := pythonProcesses(); err != nil {
		ui.Warn("No se pudieron enumerar los procesos: " + err.Error())
	} else {
		lowRoot := strings.ToLower(root)
		var targets []process
		for _, p := range procs {
			if (p.CommandLine != "" && strings.Contains(strings.ToLower(p.CommandLine), lowRoot)) ||
				(p.ExecutablePath != "" && strings.HasPrefix(strings.ToLower(p.ExecutablePath), lowRoot)) {
				targets = append(targets, p)
			}
		}
		if len(targets) > 0 {
			ui.Info("Deteniendo " + itoa(len(targets)) + " proceso(s) de ComfyUI...")
			for _, t := range targets {
				if proc, err := os.FindProcess(t.ProcessID); err == nil {
					_ = proc.Kill()
				}
			}
			// Dar tiempo a que Windows libere los descriptores.
			time.Sleep(800 * time.Millisecond)
		}
	}

	// 2. Apartar lo que se quiera conservar, fuera del arbol, antes de
	// borrar: un fallo al apartar aborta sin haber destruido nada.
	stamp := time.Now().Format("20060102-150405")
	type keep struct{ name, label string }
	var keeps []keep
	if opt.KeepModels {
		keeps = append(keeps, keep{"models", "modelos"})
	}
	if opt.KeepNodes {
		keeps = append(keeps, keep{"custom_nodes", "nodos personalizados"})
	}
	type saved struct{ name, backup string }
	var preserved []saved
	for _, k := range keeps {
		src := filepath.Join(comfyDir, k.name)
		if !exists(src) {
			continue
		}
		backup := filepath.Join(root, k.name+"_backup_"+stamp)
		ui.Info("Preservando " + k.label + " en: " + filepath.Base(backup))
		if err := os.Rename(src, backup); err != nil {
			ui.Error("No se pudo preservar '" + k.name + "': " + err.Error())
			ui.Error("Se aborta el reset para no perder nada.")
			for _, d := range preserved {
				_ = os.Rename(d.backup, filepath.Join(comfyDir, d.name))
			}
			return false
		}
		preserved = append(preserved, saved{k.name, backup})
	}

	// 3. Entorno virtual.
	if exists(venvDir) {
		ui.Info("Eliminando entorno virtual (.venv)...")
		removeWithRetry(venvDir)
		ui.Success("Entorno virtual .venv eliminado.")
	}

	// 4. Directorio de ComfyUI.
	if exists(comfyDir) {
		ui.Info("Eliminando directorio ComfyUI...")
		removeWithRetry(comfyDir)
		ui.Success("Directorio ComfyUI eliminado.")
	}

	// Devolver lo preservado. 'provision apply' detecta despues que falta el
	// codigo y clona igualmente, en vez de darlo por instalado.
	for _, d := range preserved {
		if !exists(d.backup) {
			continue
		}
		_ = os.MkdirAll(comfyDir, 0o755)
		if err := os.Rename(d.backup, filepath.Join(comfyDir, d.name)); err != nil {
			ui.Error("No se pudo restaurar '" + d.name + "' automaticamente.")
			ui.Warn("Sigue intacto en: " + d.backup)
		} else {
			ui.Success("Restaurado: " + installDir + "/" + d.name)
		}
	}

	// 5. Configuracion local.
	if !opt.KeepConfig && exists(cfgPath) {
		ui.Info("Eliminando configuracion local etc/config.json...")
		_ = os.Remove(cfgPath)
		ui.Success("Archivo etc/config.json eliminado (se restablecera en el proximo provision apply o probe).")
	}

	ui.Banner("[OK] Restablecimiento completado.", ui.LevelSuccess)
	ui.Info("Para aprovisionar de nuevo, ejecuta: .\\comodo.ps1 provision apply")
	return true
}
