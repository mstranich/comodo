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
	"comodo/internal/ordered"
	"comodo/internal/ui"
)

// GetOptions son las opciones de 'models get'.
type GetOptions struct {
	Type    string // carpeta de ComfyUI; manda sobre lo deducido
	Variant string // texto que elige el archivo sin preguntar
	Name    string // nombre del archivo en disco
}

// InventoryFile es el inventario del almacen. Vive junto a los modelos para
// que lo compartan todas las instalaciones que apunten ahi.
func InventoryFile(dir string) string { return filepath.Join(dir, "comodo-models.json") }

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
		ui.Info("Descarga cancelada.")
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
		if f.Size > 0 {
			detail = strings.TrimSpace(detail + "  (" + models.HumanSize(f.Size) + ")")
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

// ModelsGet descarga un modelo de Civitai o Hugging Face al almacen.
func ModelsGet(refText string, opt GetOptions) bool {
	cfg := LoadConfig()
	dir := ModelsDir(cfg)
	if dir == "" {
		// Sin almacen no hay destino: ComfyUI/ es del usuario, no del gestor.
		ui.Error("No hay carpeta de modelos configurada.")
		ui.Info("Fijala con: .\\comodo.ps1 provision set models_dir D:\\Models")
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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	client := models.NewClient(models.LoadTokens(filepath.Join(Root(), ".env")))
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
		if alreadyThere(dest, file) {
			ui.Success("Ya estaba descargado y coincide con el origen.")
			recordInventory(dir, folder, name, res, file)
			return true
		}
		ui.Error("Ya existe un archivo distinto en " + dest + ".")
		ui.Info("Descargalo con otro nombre: --name <archivo>")
		return false
	}
	if exists(dest + ".part") {
		ui.Info("Hay una descarga parcial; se intenta reanudar.")
	}

	started := time.Now()
	last := time.Time{}
	err = client.Download(ctx, file, dest, func(done, total int64) {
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
		ui.Success("Descargado. El origen no publica SHA256 para este archivo; no se verifico.")
	}
	recordInventory(dir, folder, name, res, file)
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

// recordInventory anota el archivo en el inventario del almacen.
func recordInventory(dir, folder, name string, res *models.Resolved, f models.File) {
	path := InventoryFile(dir)
	inv := &ordered.Object{}
	if data, err := os.ReadFile(path); err == nil {
		if v, err := ordered.Parse(data); err == nil {
			if o, ok := v.(*ordered.Object); ok {
				inv = o
			}
		}
	}
	entries := inv.Obj("models")
	if entries == nil {
		entries = &ordered.Object{}
		inv.Set("models", entries)
	}
	inv.SetDefault("version", 1)

	entry := ordered.New(
		"source", string(res.Ref.Source),
		"ref", res.Ref.String(),
		"title", res.Title,
		"version", res.Version,
		"file", f.Name,
		"sha256", f.SHA256,
		"page", res.Page,
		"downloaded", time.Now().UTC().Format(time.RFC3339),
	)
	if f.Size > 0 {
		entry.Set("size", f.Size)
	}
	entries.Set(folder+"/"+name, entry)

	data, err := ordered.Marshal(inv)
	if err == nil {
		err = os.WriteFile(path, append(data, '\n'), 0o644)
	}
	if err != nil {
		ui.Warn("No se pudo actualizar el inventario " + path + ": " + err.Error())
	}
}
