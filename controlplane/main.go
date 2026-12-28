//go:build darwin || linux

package main

import (
	"context"
	"io"
	"os"

	"github.com/codedone-organization/m-factory/controlplane/internal/cli"
	"github.com/codedone-organization/m-factory/shared/program"
)

var version = "dev"

func main() {
	os.Exit(program.Main("m-factory", func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
		return cli.Execute(ctx, args, stdin, stdout, stderr, version)
	}))
}
