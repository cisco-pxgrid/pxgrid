// Command pxgridctl is a CLI for Cisco ISE pxGrid 2.0.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/einarnn/pxgrid-util-go/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := cli.NewRootCmd(os.Stdout, os.Stderr).ExecuteContext(ctx)
	stop()
	if err != nil {
		os.Exit(1)
	}
}
