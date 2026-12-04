package main

import (
	"os"

	"github.com/procrastivity/wip-server/internal/server"
)

func main() {
	os.Exit(server.Run(os.Args[1:], os.Stdout, os.Stderr))
}
