package app

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"comodo/internal/models"
)

func sha(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// fakeOrigins simula Civitai y Hugging Face. latest es el contenido actual
// de cada archivo; versions indica la ultima version de Civitai.
type fakeOrigins struct {
	srv       *httptest.Server
	civitaiV  int    // ultima version del modelo 10
	civitaiV1 []byte // contenido de la version 21
	civitaiV2 []byte // contenido de la version 22
	hfData    []byte
	known     map[string]bool // hashes que Civitai identifica
}

func newFake(t *testing.T) *fakeOrigins {
	f := &fakeOrigins{civitaiV: 21, civitaiV1: []byte("lora v1"), civitaiV2: []byte("lora v2 mejor"),
		hfData: []byte("vae original"), known: map[string]bool{}}
	version := func(id int) string {
		data := f.civitaiV1
		if id == 22 {
			data = f.civitaiV2
		}
		return fmt.Sprintf(`{"id":%d,"name":"v%d","modelId":10,"model":{"name":"Estilo","type":"LORA"},
			"files":[{"name":"estilo_v%d.safetensors","type":"Model","downloadUrl":"%s/dl/%d",
			"metadata":{"fp":"fp16","format":"SafeTensor"},"hashes":{"SHA256":"%s"}}]}`,
			id, id-20, id-20, f.srv.URL, id, strings.ToUpper(sha(data)))
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case p == "/api/v1/models/10":
			fmt.Fprintf(w, `{"id":10,"name":"Estilo","type":"LORA","modelVersions":[%s]}`, version(f.civitaiV))
		case p == "/api/v1/model-versions/21" || p == "/api/v1/model-versions/22":
			fmt.Fprint(w, version(map[string]int{"21": 21, "22": 22}[p[len(p)-2:]]))
		case strings.HasPrefix(p, "/api/v1/model-versions/by-hash/"):
			h := strings.TrimPrefix(p, "/api/v1/model-versions/by-hash/")
			if !f.known[h] {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			fmt.Fprint(w, version(21))
		case p == "/dl/21":
			w.Write(f.civitaiV1)
		case p == "/dl/22":
			w.Write(f.civitaiV2)
		case p == "/api/models/org/repo/revision/main":
			fmt.Fprintf(w, `{"sha":"%s"}`, sha(f.hfData)[:40])
		case strings.HasPrefix(p, "/api/models/org/repo/tree/"):
			fmt.Fprintf(w, `[{"type":"file","path":"split_files/vae/v.safetensors","size":1,"lfs":{"oid":"%s","size":%d}}]`,
				sha(f.hfData), len(f.hfData))
		case strings.HasPrefix(p, "/org/repo/resolve/"):
			w.Write(f.hfData)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.srv.Close)
	old := newModelsClient
	newModelsClient = func() *models.Client {
		c := models.NewClient(models.Tokens{})
		c.HTTP = f.srv.Client()
		c.CivitaiAPI = f.srv.URL + "/api/v1"
		c.HFBase = f.srv.URL
		return c
	}
	t.Cleanup(func() { newModelsClient = old })
	return f
}

// withStore prepara una raiz con models_dir apuntando a un almacen temporal.
func withStore(t *testing.T) string {
	t.Helper()
	withRoot(t, "")
	store := filepath.Join(t.TempDir(), "store")
	capture(t, func() { SetConfigProperty("models_dir", store, "provision") })
	return store
}

func TestGetUpdateRemoveCivitai(t *testing.T) {
	fake := newFake(t)
	store := withStore(t)

	var ok bool
	capture(t, func() { ok = ModelsGet("civitai:10", GetOptions{}) })
	if !ok || read(t, filepath.Join(store, "loras", "estilo_v1.safetensors")) != "lora v1" {
		t.Fatal("no se descargo la v1")
	}
	inv := LoadInventory(store)
	if e := inv.Models["loras/estilo_v1.safetensors"]; e == nil || e.Pinned || e.Ref != "civitai:10@21" {
		t.Fatalf("inventario incorrecto: %+v", inv.Models)
	}

	// Sale la v2: --check solo informa.
	fake.civitaiV = 22
	out := capture(t, func() { ModelsUpdate("", true, false) })
	if !strings.Contains(out, "nueva: v2") || exists(filepath.Join(store, "loras", "estilo_v2.safetensors")) {
		t.Fatalf("--check deberia informar sin descargar:\n%s", out)
	}
	capture(t, func() { ok = ModelsUpdate("estilo", false, true) })
	if !ok || read(t, filepath.Join(store, "loras", "estilo_v2.safetensors")) != "lora v2 mejor" {
		t.Fatal("no se actualizo a la v2")
	}
	if exists(filepath.Join(store, "loras", "estilo_v1.safetensors")) {
		t.Error("deberia borrarse la v1")
	}
	inv = LoadInventory(store)
	if _, old := inv.Models["loras/estilo_v1.safetensors"]; old || inv.Models["loras/estilo_v2.safetensors"] == nil {
		t.Fatalf("inventario tras update: %v", inv.Keys())
	}
	out = capture(t, func() { ModelsUpdate("", true, false) })
	if !strings.Contains(out, "al dia") {
		t.Errorf("deberia estar al dia:\n%s", out)
	}

	capture(t, func() { ok = ModelsRemove("estilo_v2.safetensors", true) })
	if !ok || exists(filepath.Join(store, "loras", "estilo_v2.safetensors")) || len(LoadInventory(store).Models) != 0 {
		t.Error("remove no borro el archivo o la entrada")
	}
}

func TestPinnedVersionIsNotUpdated(t *testing.T) {
	fake := newFake(t)
	store := withStore(t)
	capture(t, func() { ModelsGet("civitai:10@21", GetOptions{}) })
	fake.civitaiV = 22
	out := capture(t, func() { ModelsUpdate("", false, true) })
	if !strings.Contains(out, "fijada") || !exists(filepath.Join(store, "loras", "estilo_v1.safetensors")) {
		t.Errorf("una version fijada no deberia moverse:\n%s", out)
	}
}

func TestUpdateHuggingFaceReplacesInPlace(t *testing.T) {
	fake := newFake(t)
	store := withStore(t)
	var ok bool
	capture(t, func() {
		ok = ModelsGet("hf:org/repo/split_files/vae/v.safetensors", GetOptions{Name: "mio.safetensors"})
	})
	path := filepath.Join(store, "vae", "mio.safetensors")
	if !ok || read(t, path) != "vae original" {
		t.Fatal("no se descargo de Hugging Face")
	}
	// Elegido de una lista: el inventario guarda la ruta exacta, no el repo.
	capture(t, func() { ModelsGet("hf:org/repo", GetOptions{Variant: "v.safetensors", Name: "otro.safetensors"}) })
	if e := LoadInventory(store).Models["vae/otro.safetensors"]; e == nil || e.Ref != "hf:org/repo/split_files/vae/v.safetensors" {
		t.Errorf("referencia guardada: %+v", e)
	}
	fake.hfData = []byte("vae corregido")
	capture(t, func() { ok = ModelsUpdate("mio", false, true) })
	if !ok || read(t, path) != "vae corregido" {
		t.Errorf("deberia reemplazarse en el mismo nombre: %q", read(t, path))
	}
}

func TestScanIdentifiesAndPrunes(t *testing.T) {
	fake := newFake(t)
	store := withStore(t)
	write(t, filepath.Join(store, "loras", "renombrado.safetensors"), string(fake.civitaiV1))
	write(t, filepath.Join(store, "checkpoints", "sub", "propio.safetensors"), "algo casero")
	write(t, filepath.Join(store, "checkpoints", "notas.txt"), "no es un modelo")
	fake.known[sha(fake.civitaiV1)] = true

	// Una entrada cuyo archivo ya no existe.
	inv := LoadInventory(store)
	inv.Models["vae/borrado.safetensors"] = &InventoryEntry{Source: "hf"}
	inv.Save(store)

	var ok bool
	out := capture(t, func() { ok = ModelsScan() })
	if !ok {
		t.Fatalf("scan fallo:\n%s", out)
	}
	inv = LoadInventory(store)
	if e := inv.Models["loras/renombrado.safetensors"]; e == nil || e.Source != "civitai" || e.Ref != "civitai:10@21" {
		t.Errorf("no identifico el archivo de Civitai: %+v", e)
	}
	if e := inv.Models["checkpoints/sub/propio.safetensors"]; e == nil || e.Source != "local" {
		t.Errorf("deberia quedar sin identificar: %+v", e)
	}
	if _, ok := inv.Models["checkpoints/notas.txt"]; ok {
		t.Error("un .txt no es un modelo")
	}
	if _, ok := inv.Models["vae/borrado.safetensors"]; ok {
		t.Error("deberia quitarse la entrada sin archivo")
	}

	// Un segundo scan no vuelve a calcular hashes de lo ya visto.
	out = capture(t, func() { ModelsScan() })
	if strings.Contains(out, "Calculando") {
		t.Errorf("volvio a calcular hashes:\n%s", out)
	}
}

func TestInventoryFind(t *testing.T) {
	inv := &Inventory{Models: map[string]*InventoryEntry{
		"loras/a.safetensors":       {Title: "Estilo Acuarela"},
		"checkpoints/a.safetensors": {},
		"vae/b.safetensors":         {},
	}}
	if hits, ok := inv.Find("a.safetensors"); ok || len(hits) != 2 {
		t.Error("un nombre repetido es ambiguo")
	}
	if hits, ok := inv.Find("loras/a.safetensors"); !ok || hits[0] != "loras/a.safetensors" {
		t.Error("clave exacta")
	}
	if hits, ok := inv.Find("acuarela"); !ok || hits[0] != "loras/a.safetensors" {
		t.Error("por titulo")
	}
	if _, ok := inv.Find("nada"); ok {
		t.Error("inexistente")
	}
}
