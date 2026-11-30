package main

import (
	"fmt"
	"os"
	"runtime"

	"github.com/gcxixi/skillctl/internal/cli"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	cmd := cli.NewRootCmd(cli.BuildInfo{
		Version: fmt.Sprintf("%s (%s/%s)", version, runtime.GOOS, runtime.GOARCH),
		Commit:  commit,
		Date:    date,
	})
	if err := cmd.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}
