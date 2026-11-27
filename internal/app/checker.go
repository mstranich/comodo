package app

import (
	"net/http"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/windows/registry"

	"comodo/internal/ui"
)

// updateSessionPath incorpora al PATH del proceso las rutas nuevas de
// Machine y User. Solo anade las que falten, para no descartar lo que la
// sesion ya hubiera agregado.
func updateSessionPath() {
	existing := strings.Split(os.Getenv("PATH"), ";")
	var fromReg []string
	for _, src := range []struct {
		root registry.Key
		path string
	}{
		{registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`},
		{registry.CURRENT_USER, `Environment`},
	} {
		k, err := registry.OpenKey(src.root, src.path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		v, _, err := k.GetStringValue("Path")
		k.Close()
		if err == nil {
			if expanded, err := registry.ExpandString(v); err == nil {
				v = expanded
			}
			fromReg = append(fromReg, strings.Split(v, ";")...)
		}
	}
	var missing []string
	for _, p := range fromReg {
		if p != "" && !containsFold(existing, p) && !containsFold(missing, p) {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		os.Setenv("PATH", strings.Join(append(existing, missing...), ";"))
	}
}

// offerWinget ofrece instalar una herramienta con winget. Devuelve la ruta
// encontrada tras instalar, o "".
func offerWinget(label, id string, find func() string) string {
	answer := ui.Ask("Deseas instalar '" + label + "' ahora mismo mediante WinGet? (S/n)")
	if answer != "" && !strings.ContainsAny(answer[:1], "sSyY") {
		ui.Info("Instalacion de " + label + " omitida por el usuario.")
		return ""
	}
	ui.Info("Instalando " + label + " con winget...")
	if !RunOK("winget", "install", "--id", id, "-e", "--accept-source-agreements", "--accept-package-agreements") {
		ui.Error("Error al ejecutar winget para instalar " + label + ".")
		return ""
	}
	updateSessionPath()
	if p := find(); p != "" {
		ui.Success(label + " instalado correctamente: " + p)
		return p
	}
	ui.Warn(label + " se instalo pero requiere reiniciar la terminal para actualizar el PATH.")
	return ""
}

// PreRequisites verifica uv, git y la conectividad.
func PreRequisites(dryRun bool) bool {
	ui.StepHeader("Comprobacion de Dependencias Previas (pre-requisites)")
	if dryRun {
		ui.Info("Modo DRY-RUN activo: Solo se inspeccionara el sistema, sin realizar cambios.")
	}
	allOK := true

	check := func(label, id string, find func() string) {
		if exe := find(); exe != "" {
			if v, err := Output(exe, "--version"); err == nil {
				ui.Success(label + ": " + v + " (" + exe + ")")
			} else {
				ui.Success(label + " encontrado en: " + exe)
			}
			return
		}
		ui.Warn("No se encontro '" + label + "' en PATH ni en las rutas estandar.")
		if dryRun {
			ui.Info("Para instalarlo ejecuta: winget install --id " + id + " -e")
			allOK = false
			return
		}
		if offerWinget(label, id, find) == "" {
			allOK = false
		}
	}
	check("uv", "astral-sh.uv", FindUv)
	check("Git", "Git.Git", FindGit)

	ui.Info("Verificando conectividad a servicios requeridos...")
	client := &http.Client{Timeout: 5 * time.Second}
	for _, s := range []struct{ name, url string }{
		{"GitHub", "https://github.com"},
		{"PyPI", "https://pypi.org"},
	} {
		resp, err := client.Head(s.url)
		if err == nil {
			resp.Body.Close()
			ui.Success("Conectividad " + s.name + ": OK")
		} else {
			ui.Warn("No se pudo contactar " + s.name + " (" + s.url + "): " + err.Error())
		}
	}

	ui.Println("")
	if allOK {
		ui.Success("Todas las dependencias previas estan listas. Puedes continuar con 'comodo.ps1 probe'.")
	} else {
		ui.Warn("Faltan dependencias para operar con normalidad. Revisa los mensajes anteriores.")
	}
	return allOK
}
