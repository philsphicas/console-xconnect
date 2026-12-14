// Command console-xconnect is a patch panel for labs: it joins pairs of
// byte-stream endpoints listed in the XC_CABLES environment variable.
package main

import (
	"flag"
	"fmt"
	"os"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return
	}

	fmt.Fprintln(os.Stderr, "console-xconnect: not implemented yet")
	os.Exit(1)
}
