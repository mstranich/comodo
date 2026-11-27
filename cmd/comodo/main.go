// Comando comodo: gestor de ComfyUI para Windows.
package main

import (
	"os"

	"comodo/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:]))
}
