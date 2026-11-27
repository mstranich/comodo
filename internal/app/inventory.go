package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"comodo/internal/models"
	"comodo/internal/ui"
)

// InventoryEntry describe un archivo del almacen.
type InventoryEntry struct {
	Source     string `json:"source"`           // civitai, hf o local (sin identificar)
	Ref        string `json:"ref,omitempty"`    // referencia resuelta, con version o commit
	Pinned     bool   `json:"pinned,omitempty"` // el usuario pidio esa version: update no la mueve
	Title      string `json:"title,omitempty"`
	Version    string `json:"version,omitempty"`
	File       string `json:"file,omitempty"`  // nombre en el origen
	Label      string `json:"label,omitempty"` // variante elegida, para seguirla al actualizar
	SHA256     string `json:"sha256,omitempty"`
	Size       int64  `json:"size,omitempty"`
	Page       string `json:"page,omitempty"`
	Downloaded string `json:"downloaded,omitempty"`
	// ModTime evita volver a calcular el hash de un archivo sin identificar.
	ModTime string `json:"mtime,omitempty"`
}

// Inventory es <models_dir>/comodo-models.json. Vive junto a los modelos para
// que lo compartan todas las instalaciones que apunten ahi.
type Inventory struct {
	Version int                        `json:"version"`
	Models  map[string]*InventoryEntry `json:"models"` // clave: carpeta/archivo
}

// InventoryFile devuelve la ruta del inventario del almacen.
func InventoryFile(dir string) string { return filepath.Join(dir, "comodo-models.json") }

// LoadInventory lee el inventario; uno ausente es un inventario vacio.
func LoadInventory(dir string) *Inventory {
	inv := &Inventory{Version: 1, Models: map[string]*InventoryEntry{}}
	data, err := os.ReadFile(InventoryFile(dir))
	if err != nil {
		return inv
	}
	if err := json.Unmarshal(data, inv); err != nil {
		ui.Warn("Inventario ilegible (" + err.Error() + "); se reconstruye con 'models scan'.")
		return &Inventory{Version: 1, Models: map[string]*InventoryEntry{}}
	}
	if inv.Models == nil {
		inv.Models = map[string]*InventoryEntry{}
	}
	return inv
}

// Save escribe el inventario de forma atomica.
func (inv *Inventory) Save(dir string) {
	data, err := json.MarshalIndent(inv, "", "  ")
	if err == nil {
		tmp := InventoryFile(dir) + ".tmp"
		if err = os.WriteFile(tmp, append(data, '\n'), 0o644); err == nil {
			err = os.Rename(tmp, InventoryFile(dir))
		}
	}
	if err != nil {
		ui.Warn("No se pudo guardar el inventario: " + err.Error())
	}
}

// Keys devuelve las claves ordenadas.
func (inv *Inventory) Keys() []string {
	keys := make([]string, 0, len(inv.Models))
	for k := range inv.Models {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Find busca una entrada por clave exacta, por nombre de archivo o por un
// fragmento inequivoco de la clave o del titulo.
func (inv *Inventory) Find(name string) ([]string, bool) {
	needle := strings.ToLower(filepath.ToSlash(name))
	for _, k := range inv.Keys() {
		if strings.ToLower(k) == needle {
			return []string{k}, true
		}
	}
	var hits []string
	for _, k := range inv.Keys() {
		if strings.ToLower(filepath.Base(k)) == needle {
			hits = append(hits, k)
		}
	}
	if len(hits) == 0 {
		for _, k := range inv.Keys() {
			e := inv.Models[k]
			if strings.Contains(strings.ToLower(k), needle) || strings.Contains(strings.ToLower(e.Title), needle) {
				hits = append(hits, k)
			}
		}
	}
	return hits, len(hits) == 1
}

// entryFor arma la entrada de un archivo recien descargado o identificado.
func entryFor(res *models.Resolved, f models.File, pinned bool) *InventoryEntry {
	ref := res.Ref
	// Si se eligio el archivo de una lista, la referencia nombraba el repo o
	// una carpeta: se guarda la ruta exacta para que 'update' siga ese archivo.
	if ref.Source == models.HuggingFace {
		ref.Path = f.Label
	}
	e := &InventoryEntry{
		Source:     string(ref.Source),
		Ref:        ref.String(),
		Pinned:     pinned,
		Title:      res.Title,
		Version:    res.Version,
		File:       f.Name,
		Label:      f.Label,
		SHA256:     f.SHA256,
		Size:       f.Size,
		Page:       res.Page,
		Downloaded: time.Now().UTC().Format(time.RFC3339),
	}
	// En Hugging Face la etiqueta es la ruta, que ya va en la referencia.
	if res.Ref.Source == models.HuggingFace {
		e.Label = ""
	}
	return e
}

// recordInventory anota el archivo en el inventario del almacen.
func recordInventory(dir, folder, name string, res *models.Resolved, f models.File, pinned bool) {
	inv := LoadInventory(dir)
	e := entryFor(res, f, pinned)
	if fi, err := os.Stat(filepath.Join(dir, folder, name)); err == nil && e.Size == 0 {
		e.Size = fi.Size()
	}
	inv.Models[folder+"/"+name] = e
	inv.Save(dir)
}
