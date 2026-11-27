// Package ui reune la salida de consola: colores ANSI, prefijos y preguntas.
package ui

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// Codigos ANSI. Los "Dark*" corresponden a los -ForegroundColor de PowerShell.
const (
	Reset    = "\x1b[0m"
	Bold     = "\x1b[1m"
	Cyan     = "\x1b[36m"
	Green    = "\x1b[32m"
	Yellow   = "\x1b[33m"
	Red      = "\x1b[31m"
	Gray     = "\x1b[90m"
	DarkCyan = "\x1b[36m"
	LtYellow = "\x1b[93m"
	LtCyan   = "\x1b[96m"
)

// Println escribe una linea en la salida estandar.
func Println(a ...any) { fmt.Fprintln(os.Stdout, a...) }

// Printf escribe con formato en la salida estandar.
func Printf(format string, a ...any) { fmt.Fprintf(os.Stdout, format, a...) }

// Colored escribe una linea completa en un color.
func Colored(color, msg string) { Println(color + msg + Reset) }

// StepHeader escribe el titulo de un paso.
func StepHeader(title string) { Println("\n" + Bold + Cyan + "==> " + title + Reset) }

// Section escribe la cabecera de un bloque, como "  [Hardware]".
func Section(title string) { Colored(DarkCyan, "\n  ["+title+"]") }

// Info escribe un mensaje informativo.
func Info(msg string) { Println(Cyan + "[INFO]" + Reset + " " + msg) }

// Success escribe un mensaje de exito.
func Success(msg string) { Println(Green + "[ OK ]" + Reset + " " + msg) }

// Warn escribe un aviso.
func Warn(msg string) { Println(Yellow + "[WARN]" + Reset + " " + msg) }

// Error escribe un error.
func Error(msg string) { Println(Red + "[ERR ]" + Reset + " " + msg) }

// KeyVal escribe una fila clave : valor con la columna de 22 caracteres.
func KeyVal(key, value string) { KeyValW(key, value, 22) }

// KeyValW escribe una fila clave : valor con el ancho de columna indicado.
func KeyValW(key, value string, width int) {
	pad := key
	if n := len([]rune(key)); n < width {
		pad += strings.Repeat(" ", width-n)
	}
	Println("  " + Bold + pad + Reset + " : " + Cyan + value + Reset)
}

// Nivel de un banner.
type Level int

// Niveles de banner.
const (
	LevelSuccess Level = iota
	LevelWarning
	LevelError
)

// Banner escribe un mensaje destacado entre lineas en blanco.
func Banner(msg string, level Level) {
	color := Green
	switch level {
	case LevelWarning:
		color = Yellow
	case LevelError:
		color = Red
	}
	Println("\n" + Bold + color + msg + Reset + "\n")
}

var stdin = bufio.NewReader(os.Stdin)

// Ask pregunta al usuario y devuelve su respuesta sin espacios extremos.
func Ask(prompt string) string {
	Printf("%s: ", prompt)
	line, _ := stdin.ReadString('\n')
	return strings.TrimSpace(line)
}

// Yes indica si la respuesta es una afirmacion explicita (s, si, y, yes).
func Yes(answer string) bool {
	switch strings.ToLower(answer) {
	case "s", "si", "y", "yes":
		return true
	}
	return false
}
