package main

import (
	"os"

	"github.com/josuebrunel/jokod/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:], os.Stdout, os.Stderr, os.Stdin))
}
