// Package models resuelve y descarga modelos de Civitai y Hugging Face.
//
// No conoce etc/config.json: recibe la carpeta destino y los tokens, y
// devuelve lo que descargo. La configuracion la maneja internal/app.
package models

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Source es el origen de un modelo.
type Source string

// Origenes soportados.
const (
	Civitai     Source = "civitai"
	HuggingFace Source = "hf"
)

// Ref es una referencia ya interpretada.
type Ref struct {
	Source Source

	// Civitai
	ModelID   int
	VersionID int // 0: la ultima

	// Hugging Face
	Repo     string // org/nombre
	Path     string // ruta dentro del repo; "" lista los archivos
	Revision string // rama, tag o commit; "" es main
}

func (r Ref) String() string {
	switch r.Source {
	case Civitai:
		s := "civitai:" + strconv.Itoa(r.ModelID)
		if r.VersionID != 0 {
			s += "@" + strconv.Itoa(r.VersionID)
		}
		return s
	default:
		s := "hf:" + r.Repo
		if r.Path != "" {
			s += "/" + r.Path
		}
		if r.Revision != "" {
			s += "@" + r.Revision
		}
		return s
	}
}

var (
	civitaiShort = regexp.MustCompile(`^civitai:(\d+)(?:@(\d+))?$`)
	civitaiPath  = regexp.MustCompile(`^/models/(\d+)`)
	hfRepoPart   = regexp.MustCompile(`^[A-Za-z0-9][\w.-]*$`)
)

// ParseRef interpreta una URL de Civitai o Hugging Face, o una forma corta
// (civitai:ID[@version], hf:org/repo[/ruta][@revision]).
func ParseRef(s string) (Ref, error) {
	s = strings.TrimSpace(s)
	if m := civitaiShort.FindStringSubmatch(strings.ToLower(s)); m != nil {
		r := Ref{Source: Civitai}
		r.ModelID, _ = strconv.Atoi(m[1])
		if m[2] != "" {
			r.VersionID, _ = strconv.Atoi(m[2])
		}
		return r, nil
	}
	if rest, ok := cutPrefixFold(s, "hf:"); ok {
		return parseHFShort(rest)
	}

	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return Ref{}, fmt.Errorf("no es una URL ni una referencia conocida: %q", s)
	}
	host := strings.TrimPrefix(strings.ToLower(u.Host), "www.")
	switch host {
	case "civitai.com", "civitai.green", "civitai.red":
		m := civitaiPath.FindStringSubmatch(u.Path)
		if m == nil {
			return Ref{}, fmt.Errorf("la URL de Civitai no apunta a un modelo (/models/<id>): %q", s)
		}
		r := Ref{Source: Civitai}
		r.ModelID, _ = strconv.Atoi(m[1])
		if v := u.Query().Get("modelVersionId"); v != "" {
			if r.VersionID, err = strconv.Atoi(v); err != nil {
				return Ref{}, fmt.Errorf("modelVersionId no valido: %q", v)
			}
		}
		return r, nil
	case "huggingface.co", "hf.co":
		return parseHFURL(u.Path)
	}
	return Ref{}, fmt.Errorf("origen no soportado: %s (solo Civitai y Hugging Face)", host)
}

func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return s[len(prefix):], true
	}
	return s, false
}

// parseHFShort interpreta org/repo[/ruta][@revision].
func parseHFShort(s string) (Ref, error) {
	body, rev, _ := strings.Cut(s, "@")
	parts := strings.Split(strings.Trim(body, "/"), "/")
	if len(parts) < 2 || !hfRepoPart.MatchString(parts[0]) || !hfRepoPart.MatchString(parts[1]) {
		return Ref{}, fmt.Errorf("referencia de Hugging Face no valida: %q (se espera hf:org/repo[/ruta])", s)
	}
	return Ref{Source: HuggingFace, Repo: parts[0] + "/" + parts[1],
		Path: strings.Join(parts[2:], "/"), Revision: rev}, nil
}

// parseHFURL interpreta /org/repo, /org/repo/tree/<rev>[/dir] y
// /org/repo/{blob,resolve}/<rev>/<ruta>.
func parseHFURL(path string) (Ref, error) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 2 || !hfRepoPart.MatchString(parts[0]) || !hfRepoPart.MatchString(parts[1]) {
		return Ref{}, fmt.Errorf("la URL de Hugging Face no apunta a un repositorio: %q", path)
	}
	r := Ref{Source: HuggingFace, Repo: parts[0] + "/" + parts[1]}
	if len(parts) == 2 {
		return r, nil
	}
	if len(parts) < 4 {
		return Ref{}, fmt.Errorf("URL de Hugging Face incompleta: %q", path)
	}
	switch parts[2] {
	case "blob", "resolve", "tree":
		r.Revision = parts[3]
		if r.Revision == "main" {
			r.Revision = ""
		}
		r.Path = strings.Join(parts[4:], "/")
		if parts[2] != "tree" && r.Path == "" {
			return Ref{}, fmt.Errorf("la URL de Hugging Face no nombra un archivo: %q", path)
		}
	default:
		return Ref{}, fmt.Errorf("URL de Hugging Face no soportada: %q", path)
	}
	return r, nil
}
