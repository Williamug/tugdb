package main

import (
	"os"

	"github.com/williamug/tugdb/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
