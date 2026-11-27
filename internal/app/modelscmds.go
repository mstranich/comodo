package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"comodo/internal/models"
	"comodo/internal/ui"
)

// modelExtensions son los archivos que 'scan' considera modelos.
var modelExtensions = []string{".safetensors", ".gguf", ".sft", ".ckpt", ".pt", ".pth", ".bin", ".onnx"}

func isModelFile(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	for _, e := range modelExtensions {
		if ext == e {
			return true
		}
	}
	return false
}

func sourceLabel(e *InventoryEntry) string {
	switch e.Source {
	case "civitai":
		return "Civitai"
	case "hf":
		return "Hugging Face"
	}
	return "sin identificar"
}

// ModelsList muestra el inventario del almacen.
func ModelsList() bool {
	dir := storeDir()
	if dir == "" {
		return false
	}
	ui.StepHeader("Modelos en " + dir)
	inv := LoadInventory(dir)
	if len(inv.Models) == 0 {
		ui.Info("El inventario esta vacio.")
		ui.Info("Descarga con 'models get' o identifica lo que ya hay con 'models scan'.")
		return true
	}

	missing := 0
	folder := ""
	for _, key := range inv.Keys() {
		e := inv.Models[key]
		f, name, _ := strings.Cut(key, "/")
		if f != folder {
			folder = f
			ui.Section(folder)
		}
		detail := sourceLabel(e)
		if e.Title != "" && e.Source != "local" {
			detail += " · " + e.Title
		}
		if e.Version != "" && e.Source == "civitai" {
			detail += " · " + e.Version
		}
		if e.Source == "hf" && len(e.Version) >= 7 {
			detail += " · " + e.Version[:7]
		}
		if e.Pinned {
			detail += " · fijada"
		}
		size := ""
		if e.Size > 0 {
			size = "  " + models.HumanSize(e.Size)
		}
		state := ""
		if !exists(filepath.Join(dir, filepath.FromSlash(key))) {
			state = "  " + ui.Red + "[falta en disco]" + ui.Reset
			missing++
		}
		ui.Println("  " + ui.Bold + name + ui.Reset + ui.Gray + size + "  " + detail + ui.Reset + state)
	}
	ui.Println("")
	ui.Info(itoa(len(inv.Models)) + " archivo(s) en el inventario.")
	if missing > 0 {
		ui.Warn(itoa(missing) + " archivo(s) ya no estan en disco; 'models scan' los quita del inventario.")
	}
	ui.Info("Buscar versiones nuevas: .\\comodo.ps1 models update --check")
	return true
}

// pendingUpdate es una actualizacion encontrada por 'update'.
type pendingUpdate struct {
	key  string
	old  *InventoryEntry
	ref  models.Ref
	res  *models.Resolved
	file models.File
}

// findUpdate consulta el origen y devuelve la actualizacion de una entrada,
// o nil si esta al dia.
func findUpdate(ctx context.Context, client *models.Client, key string, e *InventoryEntry) (*pendingUpdate, error) {
	ref, err := models.ParseRef(e.Ref)
	if err != nil {
		return nil, err
	}
	latest := ref
	latest.VersionID, latest.Revision = 0, ""
	res, err := client.Resolve(ctx, latest)
	if err != nil {
		return nil, err
	}
	switch ref.Source {
	case models.Civitai:
		if res.Ref.VersionID == ref.VersionID {
			return nil, nil
		}
		// Se sigue la misma variante; si no aparece y hay una sola, esa.
		var pick *models.File
		for i := range res.Files {
			if e.Label != "" && strings.EqualFold(res.Files[i].Label, e.Label) {
				pick = &res.Files[i]
				break
			}
		}
		if pick == nil && len(res.Files) == 1 {
			pick = &res.Files[0]
		}
		u := &pendingUpdate{key: key, old: e, ref: ref, res: res}
		if pick != nil {
			u.file = *pick
		}
		return u, nil
	default:
		f := res.Files[0]
		if f.SHA256 == e.SHA256 && (f.SHA256 != "" || f.Size == e.Size) {
			return nil, nil
		}
		return &pendingUpdate{key: key, old: e, ref: ref, res: res, file: f}, nil
	}
}

// ModelsUpdate busca versiones nuevas y, si se confirma, las descarga.
func ModelsUpdate(name string, checkOnly, yes bool) bool {
	dir := storeDir()
	if dir == "" {
		return false
	}
	inv := LoadInventory(dir)
	keys := inv.Keys()
	if name != "" {
		hits, ok := inv.Find(name)
		if !ok {
			reportFind(name, hits)
			return false
		}
		keys = hits
	}

	ctx, stop := interruptible()
	defer stop()
	client := newModelsClient()

	ui.StepHeader("Buscando versiones nuevas")
	var updates []*pendingUpdate
	failures := 0
	for _, key := range keys {
		e := inv.Models[key]
		if e.Source == "local" {
			continue
		}
		if e.Pinned {
			ui.KeyVal(key, "version fijada; se omite")
			continue
		}
		u, err := findUpdate(ctx, client, key, e)
		if ctx.Err() != nil {
			ui.Warn("Interrumpido.")
			return false
		}
		switch {
		case err != nil:
			ui.KeyVal(key, ui.Red+"error"+ui.Reset+": "+remoteErrorText(err))
			failures++
		case u == nil:
			ui.KeyVal(key, "al dia")
		default:
			ui.KeyVal(key, ui.Yellow+"nueva: "+updateLabel(u)+ui.Reset)
			updates = append(updates, u)
		}
	}
	ui.Println("")
	if len(updates) == 0 {
		if failures == 0 {
			ui.Success("Todo al dia.")
		}
		return failures == 0
	}
	if checkOnly {
		ui.Info(itoa(len(updates)) + " actualizacion(es). Aplicalas con: .\\comodo.ps1 models update")
		return failures == 0
	}

	for _, u := range updates {
		if !applyUpdate(ctx, client, dir, inv, u, yes) {
			failures++
		}
		if ctx.Err() != nil {
			break
		}
	}
	inv.Save(dir)
	return failures == 0
}

func updateLabel(u *pendingUpdate) string {
	if u.ref.Source == models.Civitai {
		return u.res.Version
	}
	return "commit " + u.res.Version[:7]
}

func applyUpdate(ctx context.Context, client *models.Client, dir string, inv *Inventory, u *pendingUpdate, yes bool) bool {
	ui.StepHeader("Actualizando " + u.key + " -> " + updateLabel(u))
	if u.file.URL == "" {
		// La variante anterior ya no existe: que elija el usuario.
		ui.Warn("La version nueva no tiene la misma variante (" + u.old.Label + ").")
		f, ok := chooseFile(u.res.Files, "")
		if !ok {
			return false
		}
		u.file = f
	}
	if !yes && !ui.Yes(ui.Ask("Descargar "+u.file.Name+" y reemplazar "+filepath.Base(u.key)+"? (s/N)")) {
		ui.Info("Se omite.")
		return true
	}

	folder, oldName, _ := strings.Cut(u.key, "/")
	newName := u.file.Name
	// Hugging Face conserva el nombre con que se descargo (--name).
	if u.ref.Source == models.HuggingFace {
		newName = oldName
	}
	if !SafeChildPath(filepath.Join(dir, folder), newName) {
		ui.Error("Nombre de archivo no valido en el origen: '" + newName + "'.")
		return false
	}
	newKey := folder + "/" + newName
	dest := filepath.Join(dir, folder, newName)
	oldPath := filepath.Join(dir, filepath.FromSlash(u.key))

	if newKey != u.key && exists(dest) && !alreadyThere(dest, u.file) {
		ui.Error("Ya existe un archivo distinto en " + dest + ".")
		return false
	}
	// Si el nombre coincide, el .part reemplaza al viejo solo al final y
	// verificado: hasta entonces el archivo anterior sigue intacto.
	if !(newKey != u.key && exists(dest)) && !downloadTo(ctx, client, u.ref, u.file, dest) {
		return false
	}
	if newKey != u.key {
		if err := os.Remove(oldPath); err != nil && !os.IsNotExist(err) {
			ui.Warn("No se pudo borrar la version anterior " + oldPath + ": " + err.Error())
		}
		delete(inv.Models, u.key)
	}
	e := entryFor(u.res, u.file, false)
	if fi, err := os.Stat(dest); err == nil && e.Size == 0 {
		e.Size = fi.Size()
	}
	inv.Models[newKey] = e
	ui.Success(newKey + " actualizado.")
	return true
}

// ModelsScan recorre el almacen, identifica por SHA256 en Civitai lo que no
// esta en el inventario y quita las entradas cuyos archivos ya no existen.
func ModelsScan() bool {
	dir := storeDir()
	if dir == "" {
		return false
	}
	inv := LoadInventory(dir)
	ctx, stop := interruptible()
	defer stop()
	client := newModelsClient()

	ui.StepHeader("Revisando " + dir)

	for _, key := range inv.Keys() {
		if !exists(filepath.Join(dir, filepath.FromSlash(key))) {
			ui.KeyVal(key, "ya no esta en disco; se quita del inventario")
			delete(inv.Models, key)
		}
	}

	identified, unknown, failures := 0, 0, 0
	for _, folder := range models.Folders {
		root := filepath.Join(dir, folder)
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !isModelFile(d.Name()) || ctx.Err() != nil {
				return nil
			}
			rel, _ := filepath.Rel(dir, path)
			key := filepath.ToSlash(rel)
			fi, err := d.Info()
			if err != nil {
				return nil
			}
			mtime := fi.ModTime().UTC().Format(time.RFC3339)
			if e, ok := inv.Models[key]; ok && (e.Source != "local" || e.ModTime == mtime && e.Size == fi.Size()) {
				return nil
			}

			ui.Info("Calculando SHA256 de " + key + " (" + models.HumanSize(fi.Size()) + ")...")
			sum, err := models.FileSHA256(path)
			if err != nil {
				ui.Warn("No se pudo leer " + key + ": " + err.Error())
				failures++
				return nil
			}
			res, file, err := client.ByHash(ctx, sum)
			switch {
			case err != nil:
				ui.Warn(key + ": no se pudo consultar Civitai (" + remoteErrorText(err) + "); se reintenta en el proximo scan.")
				failures++
			case res != nil:
				e := entryFor(res, *file, false)
				e.Size = fi.Size()
				e.Downloaded = ""
				inv.Models[key] = e
				ui.Success(key + ": " + res.Title + " · " + res.Version + " (Civitai)")
				identified++
			default:
				inv.Models[key] = &InventoryEntry{Source: "local", SHA256: sum, Size: fi.Size(), ModTime: mtime}
				ui.KeyVal(key, "sin identificar (Civitai no lo conoce)")
				unknown++
			}
			return nil
		})
	}
	inv.Save(dir)
	if ctx.Err() != nil {
		ui.Warn("Interrumpido; lo revisado quedo guardado.")
		return false
	}
	ui.Println("")
	ui.Info(itoa(identified) + " identificado(s), " + itoa(unknown) + " sin identificar.")
	if unknown > 0 {
		ui.Info("Hugging Face no permite buscar por hash: lo que venga de ahi queda sin identificar.")
	}
	return failures == 0
}

// ModelsRemove borra un archivo del almacen y su entrada del inventario.
func ModelsRemove(name string, force bool) bool {
	dir := storeDir()
	if dir == "" {
		return false
	}
	inv := LoadInventory(dir)
	hits, ok := inv.Find(name)
	if !ok {
		reportFind(name, hits)
		return false
	}
	key := hits[0]
	path := filepath.Join(dir, filepath.FromSlash(key))
	ui.StepHeader("Eliminando modelo: " + key)
	if exists(path) && !force {
		ui.Warn("Se eliminara permanentemente: " + path)
		if !ui.Yes(ui.Ask("Confirmas la eliminacion? (s/N)")) {
			ui.Info("Eliminacion cancelada.")
			return false
		}
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		ui.Error("No se pudo eliminar " + path + ": " + err.Error())
		return false
	}
	_ = os.Remove(path + ".part")
	_ = os.Remove(path + ".part.json")
	delete(inv.Models, key)
	inv.Save(dir)
	ui.Success("'" + key + "' eliminado.")
	return true
}

func reportFind(name string, hits []string) {
	if len(hits) == 0 {
		ui.Error("No hay ningun modelo '" + name + "' en el inventario.")
		ui.Info("Mira los que hay con: .\\comodo.ps1 models list")
		return
	}
	ui.Error("'" + name + "' coincide con " + itoa(len(hits)) + " modelos; usa la ruta completa:")
	for _, h := range hits {
		ui.Println("  " + h)
	}
}

func remoteErrorText(err error) string {
	if err == models.ErrAuth {
		return "pide un token valido en .env"
	}
	return err.Error()
}
