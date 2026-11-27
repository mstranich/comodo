package app

import (
	"os"
	"path/filepath"
	"strings"

	"comodo/internal/models"
	"comodo/internal/ordered"
	"comodo/internal/ui"
)

// validModelsDir normaliza la carpeta a ruta absoluta y la rechaza si cae
// dentro de la instalacion, que es del usuario y la borra 'reset'.
func validModelsDir(value string) (string, bool) {
	if strings.TrimSpace(value) == "" {
		ui.Error("'models_dir' necesita una carpeta: provision set models_dir D:\\Models")
		return "", false
	}
	dir, err := filepath.Abs(value)
	if err != nil {
		ui.Error("Ruta no valida: '" + value + "'.")
		return "", false
	}
	cfg := LoadConfig()
	comfy, _ := filepath.Abs(filepath.Join(Root(), cfg.Obj("install").Str("install_dir")))
	if rel, err := filepath.Rel(comfy, dir); err == nil && !strings.HasPrefix(rel, "..") {
		ui.Error("La carpeta de modelos no puede estar dentro de " + comfy + ".")
		ui.Info("Esa carpeta la gestiona ComfyUI y 'provision reset' la borra.")
		return "", false
	}
	if fi, err := os.Stat(dir); err == nil && !fi.IsDir() {
		ui.Error("'" + dir + "' existe y no es una carpeta.")
		return "", false
	}
	return dir, true
}

// ModelsDir devuelve la carpeta de modelos configurada, o "".
func ModelsDir(cfg *ordered.Object) string { return cfg.Obj("install").Str("models_dir") }

// ModelPathsFile es el yaml que el gestor genera para ComfyUI. Vive en etc/
// y no toca el extra_model_paths.yaml del usuario.
func ModelPathsFile() string { return filepath.Join(Root(), "etc", "extra_model_paths.yaml") }

// writeModelPaths genera el yaml del almacen y crea sus carpetas. Devuelve
// la ruta del yaml, o "" si no hay almacen configurado o fallo.
func writeModelPaths(cfg *ordered.Object) string {
	dir := ModelsDir(cfg)
	if dir == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("# Generado por comodo a partir de install.models_dir. No editar a mano.\n")
	b.WriteString("comodo:\n")
	b.WriteString("    base_path: '" + strings.ReplaceAll(filepath.ToSlash(dir), "'", "''") + "'\n")
	// is_default: es la carpeta donde ComfyUI y sus nodos guardan primero.
	b.WriteString("    is_default: true\n")
	for _, f := range models.Folders {
		if err := os.MkdirAll(filepath.Join(dir, f), 0o755); err != nil {
			ui.Warn("No se pudo crear " + filepath.Join(dir, f) + ": " + err.Error())
		}
		b.WriteString("    " + f + ": " + f + "\n")
	}
	if err := os.WriteFile(ModelPathsFile(), []byte(b.String()), 0o644); err != nil {
		ui.Error("No se pudo escribir " + ModelPathsFile() + ": " + err.Error())
		return ""
	}
	return ModelPathsFile()
}
