package main

import (
	"os"

	"github.com/DogeNet-LLC/omgvela/internal/app"
)

var version = "0.0.1"
var commit = "dev"

func main() { os.Exit(app.Main(version, commit, os.Args[1:])) }
