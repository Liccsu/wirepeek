package main

import (
	"embed"
	"log"
	"os"

	"github.com/Liccsu/wirepeek/internal/app"
)

//go:embed all:frontend
var frontend embed.FS

//go:embed examples/uart-fault.txt
var exampleLog []byte

//go:embed mygo.json
var appManifest []byte

func main() {
	assets := app.Assets{Frontend: frontend, Example: exampleLog, Manifest: appManifest}
	if err := app.Run(os.Args[1:], assets); err != nil {
		log.Fatal(err)
	}
}
