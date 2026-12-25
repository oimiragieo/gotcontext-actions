package main

import "github.com/oimiragieo/gotcontext-actions/internal/cli"

// version is set at build time with -ldflags "-X main.version=...".
var version string

func main() {
	cli.Main(version)
}
