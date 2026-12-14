// Command console-xconnect is a patch panel for labs: it joins pairs of
// byte-stream endpoints listed in the XC_CABLES environment variable.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/philsphicas/console-xconnect/internal/cables"
	"github.com/philsphicas/console-xconnect/internal/xconnect"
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

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	code := run(ctx, os.LookupEnv, os.Stderr)
	stop()
	os.Exit(code)
}

// run cross-connects the cables in XC_CABLES until ctx is done. It returns
// the process exit code.
func run(ctx context.Context, lookupEnv func(string) (string, bool), stderr io.Writer) int {
	text, ok := lookupEnv("XC_CABLES")
	if !ok {
		fmt.Fprintln(stderr, "console-xconnect: XC_CABLES is not set")
		return 2
	}
	cs, err := cables.Parse(text)
	if err != nil {
		fmt.Fprintf(stderr, "console-xconnect: invalid XC_CABLES:\n  %s\n",
			strings.ReplaceAll(err.Error(), "\n", "\n  "))
		return 2
	}

	log := slog.New(slog.NewTextHandler(stderr, nil))
	log.Info("starting", "version", version, "cables", len(cs))
	if len(cs) == 0 {
		log.Warn("XC_CABLES has no cables; idling")
	}
	xconnect.Run(ctx, cs, xconnect.Options{Logger: log})
	log.Info("stopped")
	return 0
}
