package models

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestParseRef(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"https://civitai.com/models/12345/estilo-x?modelVersionId=67890", "civitai:12345@67890"},
		{"https://civitai.com/models/12345", "civitai:12345"},
		{"civitai:12345", "civitai:12345"},
		{"CIVITAI:12345@9", "civitai:12345@9"},
		{"https://huggingface.co/Comfy-Org/flux2/blob/main/split_files/vae/flux2-vae.safetensors", "hf:Comfy-Org/flux2/split_files/vae/flux2-vae.safetensors"},
		{"https://huggingface.co/Comfy-Org/flux2/resolve/abc123/a.gguf?download=true", "hf:Comfy-Org/flux2/a.gguf@abc123"},
		{"https://huggingface.co/Comfy-Org/flux2/tree/main/split_files", "hf:Comfy-Org/flux2/split_files"},
		{"https://huggingface.co/Comfy-Org/flux2", "hf:Comfy-Org/flux2"},
		{"hf:org/repo/dir/file.safetensors@v1", "hf:org/repo/dir/file.safetensors@v1"},
		{"hf:org/repo", "hf:org/repo"},
	}
	for _, tt := range tests {
		r, err := ParseRef(tt.in)
		if err != nil {
			t.Errorf("ParseRef(%q): %v", tt.in, err)
			continue
		}
		if r.String() != tt.want {
			t.Errorf("ParseRef(%q) = %s, quiero %s", tt.in, r, tt.want)
		}
	}
	for _, bad := range []string{
		"", "hola", "https://example.com/x", "https://civitai.com/images/1",
		"hf:solo", "https://huggingface.co/org/repo/blob/main", "civitai:abc",
	} {
		if _, err := ParseRef(bad); err == nil {
			t.Errorf("ParseRef(%q) deberia fallar", bad)
		}
	}
}

func TestFolders(t *testing.T) {
	if hfFolder("split_files/vae/flux2-vae.safetensors") != "vae" ||
		hfFolder("split_files/clip/t5.safetensors") != "text_encoders" ||
		hfFolder("vae/diffusion_pytorch_model.safetensors") != "" ||
		hfFolder("split_files/rara/x.safetensors") != "" {
		t.Error("deduccion de carpeta incorrecta")
	}
	if NormalizeFolder("UNET") != "diffusion_models" || NormalizeFolder("loras") != "loras" || NormalizeFolder("x") != "" {
		t.Error("NormalizeFolder")
	}
}

func TestLoadTokens(t *testing.T) {
	env := filepath.Join(t.TempDir(), ".env")
	os.WriteFile(env, []byte("# tokens\nCIVITAI_TOKEN=\"abc\"\nexport HF_TOKEN=hf_x\n"), 0o644)
	tok := LoadTokens(env)
	if tok.Civitai != "abc" || tok.HuggingFace != "hf_x" {
		t.Errorf("tokens = %+v", tok)
	}
	t.Setenv("HF_TOKEN", "")
	if LoadTokens(filepath.Join(t.TempDir(), "no-existe")).HuggingFace != "" {
		t.Error("sin .env no deberia haber token")
	}
}

func TestParseContentRange(t *testing.T) {
	if s, tot, ok := parseContentRange("bytes 100-199/200"); !ok || s != 100 || tot != 200 {
		t.Error("rango valido")
	}
	if _, _, ok := parseContentRange("items 1-2/3"); ok {
		t.Error("rango invalido aceptado")
	}
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func testClient(srv *httptest.Server) *Client {
	c := NewClient(Tokens{Civitai: "tok"})
	c.HTTP = srv.Client()
	c.CivitaiAPI = srv.URL + "/api/v1"
	c.HFBase = srv.URL
	return c
}

func TestResolveCivitai(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v1/models/10":
			fmt.Fprint(w, `{"id":10,"name":"Estilo","type":"LORA","modelVersions":[
				{"id":22,"name":"v2","files":[
					{"name":"estilo_v2.safetensors","type":"Model","sizeKB":1024,"downloadUrl":"u1",
					 "metadata":{"fp":"fp16","format":"SafeTensor"},"hashes":{"SHA256":"ABCD"}},
					{"name":"dataset.zip","type":"Training Data"}]},
				{"id":21,"name":"v1","files":[]}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	res, err := testClient(srv).Resolve(context.Background(), Ref{Source: Civitai, ModelID: 10})
	if err != nil {
		t.Fatal(err)
	}
	if res.Ref.VersionID != 22 || res.Folder != "loras" || len(res.Files) != 1 || res.Files[0].SHA256 != "abcd" {
		t.Errorf("resolucion incorrecta: %+v", res)
	}

	c := testClient(srv)
	c.Tokens.Civitai = ""
	if _, err := c.Resolve(context.Background(), Ref{Source: Civitai, ModelID: 10}); !errors.Is(err, ErrAuth) {
		t.Errorf("sin token deberia ser ErrAuth: %v", err)
	}
}

func TestResolveHF(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models/org/repo/revision/main":
			fmt.Fprint(w, `{"sha":"c0ffee"}`)
		case "/api/models/org/repo/tree/c0ffee":
			fmt.Fprint(w, `[
				{"type":"directory","path":"split_files"},
				{"type":"file","path":"README.md","size":10},
				{"type":"file","path":"split_files/vae/a.safetensors","size":5,"lfs":{"oid":"AA","size":500}},
				{"type":"file","path":"split_files/vae/b.safetensors","size":5,"lfs":{"oid":"bb","size":600}},
				{"type":"file","path":"split_files/loras/c.safetensors","size":5,"lfs":{"oid":"cc","size":700}}]`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := testClient(srv)

	res, err := c.Resolve(context.Background(), Ref{Source: HuggingFace, Repo: "org/repo", Path: "split_files/vae/a.safetensors"})
	if err != nil {
		t.Fatal(err)
	}
	f := res.Files[0]
	if len(res.Files) != 1 || f.SHA256 != "aa" || f.Size != 500 || f.Folder != "vae" ||
		!strings.HasSuffix(f.URL, "/org/repo/resolve/c0ffee/split_files/vae/a.safetensors") {
		t.Errorf("archivo incorrecto: %+v", res.Files)
	}

	res, _ = c.Resolve(context.Background(), Ref{Source: HuggingFace, Repo: "org/repo", Path: "split_files/vae"})
	if len(res.Files) != 2 {
		t.Errorf("una carpeta deberia listar sus 2 modelos, hay %d", len(res.Files))
	}
	res, _ = c.Resolve(context.Background(), Ref{Source: HuggingFace, Repo: "org/repo"})
	if len(res.Files) != 3 {
		t.Errorf("el repo deberia listar 3 modelos sin el README, hay %d", len(res.Files))
	}
}

// rangeServer sirve data respetando Range; cutAt corta la primera respuesta.
func rangeServer(t *testing.T, data []byte, cutAt int, ignoreRange bool) (*httptest.Server, *atomic.Int32) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		start := 0
		if rng := r.Header.Get("Range"); rng != "" && !ignoreRange {
			start, _ = strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rng, "bytes="), "-"))
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(data)-1, len(data)))
			w.Header().Set("Content-Length", strconv.Itoa(len(data)-start))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		}
		body := data[start:]
		if n == 1 && cutAt > 0 {
			// Corta la conexion a mitad de camino.
			w.Write(body[:cutAt])
			hj, _ := w.(http.Hijacker)
			conn, _, _ := hj.Hijack()
			conn.Close()
			return
		}
		w.Write(body)
	}))
	return srv, &calls
}

func TestDownloadResumesAfterCut(t *testing.T) {
	data := []byte(strings.Repeat("comodo", 50000))
	srv, calls := rangeServer(t, data, 100000, false)
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "m.safetensors")
	f := File{Name: "m.safetensors", URL: srv.URL + "/m", SHA256: sum(data)}
	if err := testClient(srv).Download(context.Background(), f, dest, nil); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dest)
	if string(got) != string(data) || calls.Load() < 2 {
		t.Errorf("contenido incorrecto o sin reanudar (%d llamadas)", calls.Load())
	}
	if _, err := os.Stat(dest + ".part"); !os.IsNotExist(err) {
		t.Error("quedo el .part")
	}
}

func TestDownloadRestartsWhenRangeIgnored(t *testing.T) {
	data := []byte(strings.Repeat("x", 4096))
	srv, _ := rangeServer(t, data, 0, true)
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "m.bin")
	f := File{Name: "m.bin", URL: srv.URL + "/m", SHA256: sum(data)}
	// Un parcial previo del mismo contenido.
	os.WriteFile(dest+".part", data[:1000], 0o644)
	os.WriteFile(dest+".part.json", []byte(`{"url":"`+f.URL+`","sha256":"`+f.SHA256+`"}`), 0o644)
	if err := testClient(srv).Download(context.Background(), f, dest, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dest); len(got) != len(data) {
		t.Errorf("se anexo una respuesta completa al parcial: %d bytes", len(got))
	}
}

func TestDownloadRejectsBadHash(t *testing.T) {
	data := []byte("contenido")
	srv, _ := rangeServer(t, data, 0, false)
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "m.bin")
	err := testClient(srv).Download(context.Background(), File{URL: srv.URL + "/m", SHA256: sum([]byte("otro"))}, dest, nil)
	if err == nil || !strings.Contains(err.Error(), "SHA256") {
		t.Fatalf("deberia fallar por hash: %v", err)
	}
	for _, p := range []string{dest, dest + ".part", dest + ".part.json"} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("quedo %s", p)
		}
	}
}

func TestDownloadInterruptKeepsPart(t *testing.T) {
	data := []byte(strings.Repeat("y", 1<<20))
	ctx, cancel := context.WithCancel(context.Background())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.Write(data[:1000])
		w.(http.Flusher).Flush()
		cancel()
		<-r.Context().Done()
	}))
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "m.bin")
	err := testClient(srv).Download(ctx, File{URL: srv.URL + "/m", SHA256: sum(data)}, dest, nil)
	if !errors.Is(err, ErrInterrupted) {
		t.Fatalf("quiero ErrInterrupted: %v", err)
	}
	if _, err := os.Stat(dest + ".part.json"); err != nil {
		t.Error("deberia quedar el parcial para reanudar")
	}
}
