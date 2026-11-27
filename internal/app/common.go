// Package app implementa los comandos del gestor. Cada archivo corresponde a
// uno de los antiguos modulos de PowerShell (Common, Config, Probe...).
package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"comodo/internal/ui"
)

// Root devuelve la raiz del proyecto.
//
// El shim comodo.ps1 la fija en COMODO_ROOT. Sin ella se toma el directorio
// padre del ejecutable cuando este vive en bin/, y si no el directorio actual.
func Root() string {
	if r := os.Getenv("COMODO_ROOT"); r != "" {
		return r
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		if strings.EqualFold(filepath.Base(dir), "bin") {
			parent := filepath.Dir(dir)
			if exists(filepath.Join(parent, "pyproject.toml")) {
				return parent
			}
		}
	}
	wd, _ := os.Getwd()
	return wd
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// FindUv localiza uv en PATH o en las rutas de instalacion habituales.
func FindUv() string {
	if p, err := exec.LookPath("uv"); err == nil {
		return p
	}
	for _, p := range []string{
		filepath.Join(os.Getenv("LOCALAPPDATA"), "bin", "uv.exe"),
		filepath.Join(os.Getenv("USERPROFILE"), ".cargo", "bin", "uv.exe"),
		filepath.Join(os.Getenv("USERPROFILE"), ".local", "bin", "uv.exe"),
		filepath.Join(os.Getenv("PROGRAMFILES"), "uv", "uv.exe"),
	} {
		if exists(p) {
			return p
		}
	}
	winget := filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "WinGet", "Packages")
	if isDir(winget) {
		var found string
		_ = filepath.WalkDir(winget, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if !d.IsDir() && strings.EqualFold(d.Name(), "uv.exe") {
				found = path
				return filepath.SkipAll
			}
			return nil
		})
		if found != "" {
			return found
		}
	}
	return ""
}

// FindGit localiza git en PATH o en las rutas de instalacion habituales.
func FindGit() string {
	if p, err := exec.LookPath("git"); err == nil {
		return p
	}
	for _, p := range []string{
		filepath.Join(os.Getenv("ProgramFiles"), "Git", "cmd", "git.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "git.exe"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Git", "cmd", "git.exe"),
	} {
		if exists(p) {
			return p
		}
	}
	return ""
}

// VenvPython devuelve la ruta del interprete del venv del proyecto.
func VenvPython() string { return filepath.Join(Root(), ".venv", "Scripts", "python.exe") }

// FindPythonInVenv devuelve el interprete del venv si existe, o "".
func FindPythonInVenv() string {
	if p := VenvPython(); exists(p) {
		return p
	}
	return ""
}

// Run ejecuta un programa con la consola heredada y devuelve su codigo.
func Run(dir, exe string, args ...string) int {
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		ui.Error(err.Error())
		return -1
	}
	return 0
}

// RunOK ejecuta un programa y devuelve si termino con exito.
func RunOK(exe string, args ...string) bool { return Run("", exe, args...) == 0 }

// Output ejecuta un programa y devuelve su salida estandar sin espacios extremos.
func Output(exe string, args ...string) (string, error) {
	out, err := exec.Command(exe, args...).Output()
	return strings.TrimSpace(string(out)), err
}

// UvPip ejecuta 'uv pip' fijando SIEMPRE el interprete de destino.
//
// 'uv pip install' sin --python resuelve el entorno a partir de VIRTUAL_ENV
// o de un .venv en el directorio actual. Como el gestor se puede invocar
// desde cualquier cwd, omitir --python instala en un entorno impredecible.
func UvPip(uvExe, pythonExe string, args ...string) bool {
	if !exists(pythonExe) {
		ui.Error("No existe el interprete de destino: " + pythonExe)
		return false
	}
	full := append([]string{"pip"}, args...)
	full = append(full, "--python", pythonExe)
	return RunOK(uvExe, full...)
}

// Objetivos de PyTorch soportados. Solo se admiten los que pyproject.toml
// declara como extras y uv.lock fija: ofrecer una version que el lock no
// cubre daria una instalacion no reproducible. Debe mantenerse en sincronia
// con CUDA_WHEEL_INDEXES en src/probe_hardware.py y con pyproject.toml.
var cudaVersions = []string{"12.6", "13.0"}

var cudaWheelIndexes = map[string]string{
	"12.6": "https://download.pytorch.org/whl/cu126",
	"13.0": "https://download.pytorch.org/whl/cu130",
}

var cudaExtras = map[string]string{
	"12.6": "cu126",
	"13.0": "cu130",
}

const (
	cpuWheelIndex = "https://download.pytorch.org/whl/cpu"
	cpuExtra      = "cpu"
)

// SupportedCudaVersions devuelve las versiones de CUDA soportadas, en orden.
func SupportedCudaVersions() []string { return append([]string(nil), cudaVersions...) }

// CudaVersionSupported indica si uv.lock cubre esa version de CUDA.
func CudaVersionSupported(v string) bool {
	_, ok := cudaWheelIndexes[strings.TrimSpace(v)]
	return ok && strings.TrimSpace(v) != ""
}

// TorchExtra devuelve el extra de pyproject.toml, o "" si no esta soportada.
func TorchExtra(cudaVersion string, cpu bool) string {
	if cpu {
		return cpuExtra
	}
	if !CudaVersionSupported(cudaVersion) {
		return ""
	}
	return cudaExtras[cudaVersion]
}

// TorchIndexURL devuelve el indice de ruedas, o "" si no esta soportada: una
// version desconocida debe ser un error visible, no otra instalacion.
func TorchIndexURL(cudaVersion string, cpu bool) string {
	if cpu {
		return cpuWheelIndex
	}
	if !CudaVersionSupported(cudaVersion) {
		return ""
	}
	return cudaWheelIndexes[cudaVersion]
}

// MergeDirectoryInto mueve el contenido de source a destination sin pisar
// nada: lo ya presente en el destino es lo que el usuario pidio preservar.
func MergeDirectoryInto(source, destination string) bool {
	entries, err := os.ReadDir(source)
	if err != nil {
		ui.Error("Error al fusionar: " + err.Error())
		return false
	}
	for _, e := range entries {
		src := filepath.Join(source, e.Name())
		dst := filepath.Join(destination, e.Name())
		if !exists(dst) {
			if err := os.Rename(src, dst); err != nil {
				ui.Error("Error al fusionar: " + err.Error())
				return false
			}
			continue
		}
		if e.IsDir() && isDir(dst) {
			if !MergeDirectoryInto(src, dst) {
				return false
			}
		}
		// Si el destino ya tiene un archivo con ese nombre, se conserva.
	}
	return true
}

var (
	dotsOnly    = regexp.MustCompile(`^\.+$`)
	driveLetter = regexp.MustCompile(`^[A-Za-z]:`)
)

// SafeChildPath verifica que name resuelva a un hijo directo de parent.
// Es la defensa contra path traversal en las operaciones destructivas.
func SafeChildPath(parent, name string) bool {
	if strings.TrimSpace(name) == "" {
		return false
	}
	if strings.ContainsAny(name, `/\`) {
		return false
	}
	if dotsOnly.MatchString(name) || driveLetter.MatchString(name) {
		return false
	}
	for _, r := range name {
		if r < 32 || strings.ContainsRune(`"<>|:*?`, r) {
			return false
		}
	}
	absParent, err := filepath.Abs(parent)
	if err != nil {
		return false
	}
	candidate, err := filepath.Abs(filepath.Join(parent, name))
	if err != nil {
		return false
	}
	return strings.EqualFold(candidate, filepath.Join(absParent, name))
}

// listNodeDirs devuelve las carpetas de dir que no son ocultas ni __pycache__.
func listNodeDirs(dir string) []os.DirEntry {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []os.DirEntry
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		n := e.Name()
		if strings.HasPrefix(n, "__pycache__") || strings.HasPrefix(n, ".") {
			continue
		}
		out = append(out, e)
	}
	return out
}

// containsFold indica si la lista contiene s sin distinguir mayusculas.
func containsFold(list []string, s string) bool {
	for _, e := range list {
		if strings.EqualFold(e, s) {
			return true
		}
	}
	return false
}
