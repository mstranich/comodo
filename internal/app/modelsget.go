package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"comodo/internal/models"
	"comodo/internal/ui"
)

// GetOptions son las opciones de 'models get'.
type GetOptions struct {
	Type    string // carpeta de ComfyUI; manda sobre lo deducido
	Variant string // texto que elige el archivo sin preguntar
	Name    string // nombre del archivo en disco
}

// storeDir devuelve la carpeta de modelos, o "" tras explicar como fijarla.
func storeDir() string {
	dir := ModelsDir(LoadConfig())
	if dir == "" {
		// Sin almacen no hay destino: ComfyUI/ es del usuario, no del gestor.
		ui.Error("No hay carpeta de modelos configurada.")
		ui.Info("Fijala con: .\\comodo.ps1 provision set models_dir D:\\Models")
	}
	return dir
}

// newModelsClient es una variable para que las pruebas apunten a un servidor local.
var newModelsClient = func() *models.Client {
	return models.NewClient(models.LoadTokens(filepath.Join(Root(), ".env")))
}

// interruptible devuelve un contexto que Ctrl+C cancela.
func interruptible() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt)
}

// chooseFile elige el archivo a descargar: el unico, el que coincide con
// --variant, o el que elija el usuario de una lista.
func chooseFile(files []models.File, variant string) (models.File, bool) {
	if variant != "" {
		var hits []models.File
		for _, f := range files {
			if strings.Contains(strings.ToLower(f.Name+" "+f.Label), strings.ToLower(variant)) {
				hits = append(hits, f)
			}
		}
		switch len(hits) {
		case 1:
			return hits[0], true
		case 0:
			ui.Error("Ningun archivo coincide con --variant '" + variant + "'.")
		default:
			ui.Error("--variant '" + variant + "' coincide con " + itoa(len(hits)) + " archivos; afinalo.")
		}
		listFiles(files)
		return models.File{}, false
	}
	if len(files) == 1 {
		return files[0], true
	}
	ui.Info("Hay " + itoa(len(files)) + " archivos para elegir:")
	listFiles(files)
	answer := ui.Ask("Numero del archivo (vacio cancela)")
	n, err := strconv.Atoi(answer)
	if err != nil || n < 1 || n > len(files) {
		ui.Info("Cancelado.")
		return models.File{}, false
	}
	return files[n-1], true
}

func listFiles(files []models.File) {
	for i, f := range files {
		detail := f.Label
		if strings.EqualFold(detail, f.Name) {
			detail = ""
		}
		if n, exact := f.ShownSize(); n > 0 {
			approx := ""
			if !exact {
				approx = "~"
			}
			detail = strings.TrimSpace(detail + "  (" + approx + models.HumanSize(n) + ")")
		}
		ui.Printf("  %s%3d%s  %s  %s%s%s\n", ui.Bold, i+1, ui.Reset, f.Name, ui.Gray, detail, ui.Reset)
	}
}

// chooseFolder pide la carpeta cuando el origen no la deja deducir.
func chooseFolder() string {
	ui.Info("No se puede deducir la carpeta del modelo. Elegi una (o usa --type):")
	for i, f := range models.Folders {
		ui.Printf("  %s%3d%s  %s\n", ui.Bold, i+1, ui.Reset, f)
	}
	answer := ui.Ask("Numero o nombre de la carpeta (vacio cancela)")
	if n, err := strconv.Atoi(answer); err == nil && n >= 1 && n <= len(models.Folders) {
		return models.Folders[n-1]
	}
	return models.NormalizeFolder(answer)
}

// downloadTo descarga con una linea de progreso y explica los errores.
func downloadTo(ctx context.Context, client *models.Client, ref models.Ref, file models.File, dest string) bool {
	if exists(dest + ".part") {
		ui.Info("Hay una descarga parcial; se intenta reanudar.")
	}
	started := time.Now()
	var last time.Time
	err := client.Download(ctx, file, dest, func(done, total int64) {
		if time.Since(last) < 500*time.Millisecond {
			return
		}
		last = time.Now()
		speed := float64(done) / time.Since(started).Seconds()
		line := "  " + models.HumanSize(done)
		if total > 0 {
			line += fmt.Sprintf(" / %s  %3.0f%%", models.HumanSize(total), float64(done)*100/float64(total))
		}
		line += "  " + models.HumanSize(int64(speed)) + "/s"
		ui.Printf("\r%-60s", line)
	})
	ui.Println("")
	switch {
	case errors.Is(err, models.ErrInterrupted):
		ui.Warn("Descarga interrumpida. Repeti el mismo comando para reanudarla.")
		return false
	case err != nil:
		reportRemoteError(ref, err)
		return false
	}
	if file.SHA256 != "" {
		ui.Success("Descargado y verificado (SHA256).")
	} else {
		ui.Success("Descargado. El origen no publica SHA256 para este archivo; se verifico solo el tamano.")
	}
	return true
}

// ModelsGet descarga un modelo de Civitai o Hugging Face al almacen.
func ModelsGet(refText string, opt GetOptions) bool {
	dir := storeDir()
	if dir == "" {
		return false
	}
	ref, err := models.ParseRef(refText)
	if err != nil {
		ui.Error(err.Error())
		return false
	}
	if opt.Type != "" && models.NormalizeFolder(opt.Type) == "" {
		ui.Error("--type no valido: '" + opt.Type + "'.")
		ui.Info("Validos: " + strings.Join(models.Folders, ", "))
		return false
	}
	// Una version o revision explicita queda fija: 'update' no la mueve.
	pinned := ref.VersionID != 0 || ref.Revision != ""

	ctx, stop := interruptible()
	defer stop()
	client := newModelsClient()

	ui.StepHeader("Descargando modelo: " + ref.String())
	res, err := client.Resolve(ctx, ref)
	if err != nil {
		reportRemoteError(ref, err)
		return false
	}
	ui.KeyVal("Modelo", res.Title)
	ui.KeyVal("Version", res.Version)

	file, ok := chooseFile(res.Files, opt.Variant)
	if !ok {
		return false
	}

	folder := models.NormalizeFolder(opt.Type)
	if folder == "" {
		folder = file.Folder
	}
	if folder == "" {
		folder = res.Folder
	}
	if folder == "" {
		if folder = chooseFolder(); folder == "" {
			ui.Info("Descarga cancelada.")
			return false
		}
	}

	name := file.Name
	if opt.Name != "" {
		name = opt.Name
	}
	targetDir := filepath.Join(dir, folder)
	if !SafeChildPath(targetDir, name) {
		ui.Error("Nombre de archivo no valido: '" + name + "'.")
		return false
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		ui.Error("No se pudo crear " + targetDir + ": " + err.Error())
		return false
	}
	dest := filepath.Join(targetDir, name)
	ui.KeyVal("Archivo", file.Name)
	ui.KeyVal("Destino", dest)

	if exists(dest) {
		if !alreadyThere(dest, file) {
			ui.Error("Ya existe un archivo distinto en " + dest + ".")
			ui.Info("Descargalo con otro nombre: --name <archivo>")
			return false
		}
		ui.Success("Ya estaba descargado y coincide con el origen.")
	} else if !downloadTo(ctx, client, ref, file, dest) {
		return false
	}

	recordInventory(dir, folder, name, res, file, pinned)
	ui.Info("ComfyUI lo vera en '" + folder + "' tras reiniciarlo o refrescar la lista de modelos.")
	return true
}

// alreadyThere indica si el archivo existente es el mismo que el del origen.
func alreadyThere(dest string, f models.File) bool {
	fi, err := os.Stat(dest)
	if err != nil {
		return false
	}
	if f.Size > 0 && fi.Size() != f.Size {
		return false
	}
	if f.SHA256 == "" {
		return f.Size > 0
	}
	ui.Info("Comprobando el archivo existente (SHA256)...")
	sum, err := models.FileSHA256(dest)
	return err == nil && sum == f.SHA256
}

func reportRemoteError(ref models.Ref, err error) {
	if errors.Is(err, models.ErrAuth) {
		token := "HF_TOKEN"
		if ref.Source == models.Civitai {
			token = "CIVITAI_TOKEN"
		}
		ui.Error("El origen pide un token valido para este modelo.")
		ui.Info("Agregalo al archivo .env de " + Root() + ":  " + token + "=<tu token>")
		return
	}
	ui.Error(err.Error())
}
