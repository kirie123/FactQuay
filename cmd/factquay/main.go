package main

import (
	"os"

	"github.com/kirie123/FactQuay/internal/client"
	"github.com/kirie123/FactQuay/internal/server"
)

func main() {
	os.Exit(run(os.Args[1:], server.Run, client.CLI))
}

func run(args []string, serve func([]string), cli func([]string) int) int {
	if len(args) > 0 {
		switch args[0] {
		case "init", "rotate", "issue", "migrate":
		default:
			return cli(args)
		}
	}
	serve(args)
	return 0
}
