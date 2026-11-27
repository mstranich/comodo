package models

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Folders son las carpetas de modelos que registra ComfyUI
// (folder_paths.py). El almacen replica esta estructura.
var Folders = []string{
	"checkpoints", "loras", "vae", "text_encoders", "diffusion_models",
	"clip_vision", "style_models", "embeddings", "vae_approx", "controlnet",
	"gligen", "upscale_models", "latent_upscale_models", "hypernetworks",
	"photomaker", "model_patches", "audio_encoders", "configs",
}

// folderAliases son los nombres antiguos que ComfyUI sigue aceptando.
var folderAliases = map[string]string{
	"clip":        "text_encoders",
	"unet":        "diffusion_models",
	"t2i_adapter": "controlnet",
}

// NormalizeFolder devuelve la carpeta de ComfyUI para un nombre, o "".
func NormalizeFolder(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	if a, ok := folderAliases[n]; ok {
		return a
	}
	for _, f := range Folders {
		if f == n {
			return f
		}
	}
	return ""
}

// File es un archivo descargable de un modelo.
type File struct {
	Name   string // nombre del archivo
	URL    string // URL de descarga
	Size   int64  // bytes; 0 si se desconoce
	SHA256 string // hex en minusculas; "" si el origen no lo publica
	Label  string // descripcion para elegir la variante
	Folder string // carpeta deducida del archivo; "" si no se sabe

	SizeHint int64 // tamano aproximado, solo para mostrar
}

// ShownSize devuelve el tamano exacto o, si no lo hay, el aproximado.
func (f File) ShownSize() (int64, bool) {
	if f.Size > 0 {
		return f.Size, true
	}
	return f.SizeHint, false
}

// Resolved es lo que se sabe de una referencia antes de descargar.
type Resolved struct {
	Ref     Ref
	Title   string // nombre del modelo
	Version string // nombre de la version (Civitai) o commit (Hugging Face)
	Folder  string // carpeta deducida del tipo de modelo; "" si no se sabe
	Page    string // pagina del modelo, para el inventario
	Files   []File
}

// Tokens son las credenciales de cada origen.
type Tokens struct{ Civitai, HuggingFace string }

// LoadTokens lee CIVITAI_TOKEN y HF_TOKEN de un archivo .env, con las
// variables de entorno como respaldo. Un .env ausente no es un error.
func LoadTokens(envFile string) Tokens {
	values := map[string]string{}
	if f, err := os.Open(envFile); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			line = strings.TrimPrefix(line, "export ")
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			v = strings.TrimSpace(v)
			if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
				v = v[1 : len(v)-1]
			}
			values[strings.TrimSpace(k)] = v
		}
	}
	get := func(k string) string {
		if v := values[k]; v != "" {
			return v
		}
		return os.Getenv(k)
	}
	return Tokens{Civitai: get("CIVITAI_TOKEN"), HuggingFace: get("HF_TOKEN")}
}

// Client consulta las APIs de Civitai y Hugging Face.
type Client struct {
	HTTP       *http.Client
	Tokens     Tokens
	CivitaiAPI string // base, sobreescribible en pruebas
	HFBase     string
}

// NewClient crea un cliente con las URLs reales.
func NewClient(t Tokens) *Client {
	return &Client{
		// Sin Timeout global: una descarga de varios GB dura lo que dure.
		// Si el servidor no responde, se corta y se reintenta.
		HTTP: &http.Client{Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			ResponseHeaderTimeout: 60 * time.Second,
			TLSHandshakeTimeout:   20 * time.Second,
		}},
		Tokens:     t,
		CivitaiAPI: "https://civitai.com/api/v1",
		HFBase:     "https://huggingface.co",
	}
}

// ErrAuth indica que el origen pide un token que falta o no sirve.
var ErrAuth = errors.New("el origen pide autenticacion")

// tokenFor devuelve el token del origen al que pertenece la URL.
func (c *Client) tokenFor(rawURL string) string {
	switch {
	case strings.HasPrefix(rawURL, c.CivitaiAPI), strings.Contains(rawURL, "civitai.com/"):
		return c.Tokens.Civitai
	case strings.HasPrefix(rawURL, c.HFBase), strings.Contains(rawURL, "huggingface.co/"):
		return c.Tokens.HuggingFace
	}
	return ""
}

func (c *Client) newRequest(ctx context.Context, rawURL string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "comodo")
	// net/http descarta Authorization al redirigir a otro dominio, asi que
	// el token no viaja a la URL firmada del almacenamiento.
	if tok := c.tokenFor(rawURL); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	return req, nil
}

func (c *Client) getJSON(ctx context.Context, rawURL string, out any) (http.Header, error) {
	req, err := c.newRequest(ctx, rawURL)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, ErrAuth
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("no existe en el origen (404)")
	case resp.StatusCode != http.StatusOK:
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return nil, fmt.Errorf("respuesta %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return resp.Header, json.NewDecoder(resp.Body).Decode(out)
}

// Resolve consulta el origen y devuelve los archivos de la referencia.
func (c *Client) Resolve(ctx context.Context, r Ref) (*Resolved, error) {
	if r.Source == Civitai {
		return c.resolveCivitai(ctx, r)
	}
	return c.resolveHF(ctx, r)
}

// --- Civitai ---------------------------------------------------------------

type civitaiFile struct {
	Name     string  `json:"name"`
	SizeKB   float64 `json:"sizeKB"`
	Type     string  `json:"type"`
	Primary  bool    `json:"primary"`
	Download string  `json:"downloadUrl"`
	Metadata struct {
		FP     string `json:"fp"`
		Size   string `json:"size"`
		Format string `json:"format"`
	} `json:"metadata"`
	Hashes map[string]string `json:"hashes"`
}

type civitaiVersion struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	ModelID int    `json:"modelId"`
	Model   struct {
		Name string `json:"name"`
		Type string `json:"type"`
	} `json:"model"`
	Files []civitaiFile `json:"files"`
}

type civitaiModel struct {
	ID       int              `json:"id"`
	Name     string           `json:"name"`
	Type     string           `json:"type"`
	Versions []civitaiVersion `json:"modelVersions"`
}

// civitaiFolders traduce el tipo de modelo de Civitai a la carpeta de ComfyUI.
var civitaiFolders = map[string]string{
	"checkpoint":       "checkpoints",
	"lora":             "loras",
	"locon":            "loras",
	"dora":             "loras",
	"textualinversion": "embeddings",
	"vae":              "vae",
	"controlnet":       "controlnet",
	"upscaler":         "upscale_models",
	"hypernetwork":     "hypernetworks",
}

func (c *Client) resolveCivitai(ctx context.Context, r Ref) (*Resolved, error) {
	var v civitaiVersion
	if r.VersionID != 0 {
		if _, err := c.getJSON(ctx, c.CivitaiAPI+"/model-versions/"+strconv.Itoa(r.VersionID), &v); err != nil {
			return nil, err
		}
		if r.ModelID != 0 && v.ModelID != 0 && v.ModelID != r.ModelID {
			return nil, fmt.Errorf("la version %d no pertenece al modelo %d", r.VersionID, r.ModelID)
		}
		r.ModelID = v.ModelID
	} else {
		var m civitaiModel
		if _, err := c.getJSON(ctx, c.CivitaiAPI+"/models/"+strconv.Itoa(r.ModelID), &m); err != nil {
			return nil, err
		}
		if len(m.Versions) == 0 {
			return nil, fmt.Errorf("el modelo %d no tiene versiones publicadas", r.ModelID)
		}
		// La API devuelve las versiones de la mas nueva a la mas vieja.
		v = m.Versions[0]
		v.Model.Name, v.Model.Type = m.Name, m.Type
		r.VersionID = v.ID
	}
	return civitaiResolved(r, v)
}

// ByHash busca en Civitai el modelo al que pertenece un SHA256. Devuelve
// nil, nil si Civitai no lo conoce.
func (c *Client) ByHash(ctx context.Context, sha string) (*Resolved, *File, error) {
	var v civitaiVersion
	_, err := c.getJSON(ctx, c.CivitaiAPI+"/model-versions/by-hash/"+sha, &v)
	if err != nil {
		if strings.Contains(err.Error(), "404") {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	res, err := civitaiResolved(Ref{Source: Civitai, ModelID: v.ModelID, VersionID: v.ID}, v)
	if err != nil {
		return nil, nil, err
	}
	for i := range res.Files {
		if res.Files[i].SHA256 == strings.ToLower(sha) {
			return res, &res.Files[i], nil
		}
	}
	return nil, nil, nil
}

func civitaiResolved(r Ref, v civitaiVersion) (*Resolved, error) {
	res := &Resolved{
		Ref:     r,
		Title:   v.Model.Name,
		Version: v.Name,
		Folder:  civitaiFolders[strings.ToLower(v.Model.Type)],
		Page:    fmt.Sprintf("https://civitai.com/models/%d?modelVersionId=%d", r.ModelID, r.VersionID),
	}
	for _, f := range v.Files {
		// Los datos de entrenamiento y las configuraciones no son el modelo.
		switch strings.ToLower(f.Type) {
		case "training data", "config", "archive":
			continue
		}
		var parts []string
		for _, p := range []string{f.Metadata.Format, f.Metadata.FP, f.Metadata.Size} {
			if p != "" {
				parts = append(parts, p)
			}
		}
		if f.Type != "" && !strings.EqualFold(f.Type, "Model") {
			parts = append([]string{f.Type}, parts...)
		}
		file := File{
			Name:   f.Name,
			URL:    f.Download,
			SHA256: strings.ToLower(f.Hashes["SHA256"]),
			Label:  strings.Join(parts, " "),
			// Civitai publica el tamano en KB con decimales: no es exacto,
			// asi que solo se muestra; la verificacion la hace el SHA256.
			SizeHint: int64(f.SizeKB * 1024),
		}
		if strings.EqualFold(f.Type, "VAE") {
			file.Folder = "vae"
		}
		res.Files = append(res.Files, file)
	}
	if len(res.Files) == 0 {
		return nil, fmt.Errorf("la version %d no tiene archivos de modelo", r.VersionID)
	}
	return res, nil
}

// --- Hugging Face ----------------------------------------------------------

type hfEntry struct {
	Type string `json:"type"`
	Path string `json:"path"`
	Size int64  `json:"size"`
	LFS  *struct {
		OID  string `json:"oid"`
		Size int64  `json:"size"`
	} `json:"lfs"`
}

// modelExtensions son las extensiones que se ofrecen al listar un repo.
var modelExtensions = []string{".safetensors", ".gguf", ".sft", ".ckpt", ".pt", ".pth", ".bin", ".onnx"}

var linkNext = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

// hfFolder deduce la carpeta de la ruta: los repos de Comfy-Org reparten los
// archivos en split_files/<carpeta>/.
func hfFolder(p string) string {
	parts := strings.Split(p, "/")
	for i := 0; i+1 < len(parts)-1; i++ {
		if parts[i] == "split_files" {
			return NormalizeFolder(parts[i+1])
		}
	}
	return ""
}

func (c *Client) resolveHF(ctx context.Context, r Ref) (*Resolved, error) {
	rev := r.Revision
	if rev == "" {
		rev = "main"
	}
	var info struct {
		SHA string `json:"sha"`
	}
	if _, err := c.getJSON(ctx, c.HFBase+"/api/models/"+r.Repo+"/revision/"+rev, &info); err != nil {
		return nil, err
	}

	// Se lista el arbol completo fijado al commit, paginando con el
	// encabezado Link: asi la ruta sirve igual si es archivo o carpeta.
	var entries []hfEntry
	next := c.HFBase + "/api/models/" + r.Repo + "/tree/" + info.SHA + "?recursive=true"
	for next != "" {
		var page []hfEntry
		hdr, err := c.getJSON(ctx, next, &page)
		if err != nil {
			return nil, err
		}
		entries = append(entries, page...)
		next = ""
		if m := linkNext.FindStringSubmatch(hdr.Get("Link")); m != nil {
			next = m[1]
		}
	}

	res := &Resolved{
		Ref:     r,
		Title:   r.Repo,
		Version: info.SHA,
		Page:    c.HFBase + "/" + r.Repo,
	}
	toFile := func(e hfEntry) File {
		f := File{
			Name:   path.Base(e.Path),
			URL:    c.HFBase + "/" + r.Repo + "/resolve/" + info.SHA + "/" + escapePath(e.Path),
			Size:   e.Size,
			Label:  e.Path,
			Folder: hfFolder(e.Path),
		}
		if e.LFS != nil {
			f.SHA256 = strings.ToLower(e.LFS.OID)
			f.Size = e.LFS.Size
		}
		return f
	}

	// Un archivo exacto gana; si no, la ruta se toma como carpeta.
	for _, e := range entries {
		if e.Type == "file" && r.Path != "" && e.Path == r.Path {
			res.Files = []File{toFile(e)}
			return res, nil
		}
	}
	prefix := strings.Trim(r.Path, "/")
	if prefix != "" {
		prefix += "/"
	}
	for _, e := range entries {
		if e.Type != "file" || !strings.HasPrefix(e.Path, prefix) {
			continue
		}
		ext := strings.ToLower(path.Ext(e.Path))
		for _, m := range modelExtensions {
			if ext == m {
				res.Files = append(res.Files, toFile(e))
				break
			}
		}
	}
	if len(res.Files) == 0 {
		where := r.Repo
		if r.Path != "" {
			where += "/" + r.Path
		}
		return nil, fmt.Errorf("no hay archivos de modelo en %s", where)
	}
	return res, nil
}

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = urlPathEscape(s)
	}
	return strings.Join(parts, "/")
}

// retryDelay calcula la espera exponencial entre 250 ms y 8 s.
func retryDelay(attempt int) time.Duration {
	d := 250 * time.Millisecond << attempt
	if d > 8*time.Second {
		d = 8 * time.Second
	}
	return d
}
