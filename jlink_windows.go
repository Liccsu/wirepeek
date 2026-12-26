package main

import (
	"os"

	"github.com/Liccsu/wirepeek/internal/jlink"
)

func init() {
	if len(os.Args) == 2 && os.Args[1] == "--jlink-host" {
		jlink.RunHost()
		os.Exit(0)
	}
}
