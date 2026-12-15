// Command arb is the Arbitron command-line client. It is a composition root
// only: every command, flag and output rule lives in adapter/arbcli.
package main

import (
	"context"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/arbitron/arbitron/adapter/arbcli"
	"github.com/arbitron/arbitron/adapter/buildinfo"
	"github.com/mattn/go-isatty"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := runMain(ctx, os.Args[1:], os.Getenv, os.Stdin, os.Stdout, os.Stderr, isTerminal(os.Stdout))
	stop()
	os.Exit(code)
}

// runMain runs one arb invocation with explicit process inputs and returns
// its exit code.
func runMain(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer, terminal bool) int {
	return arbcli.Run(ctx, processEnv(ctx, args, getenv, stdin, stdout, stderr, terminal))
}

// processEnv turns process inputs into the arbcli.Env. Interrupt closes when
// ctx (the SIGINT/SIGTERM context) is done. Sleep is left to arbcli's
// default; Transport stays nil (the default transport).
func processEnv(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer, terminal bool) arbcli.Env {
	if args == nil {
		args = []string{}
	}
	return arbcli.Env{
		Args:             args,
		Getenv:           getenv,
		Stdin:            stdin,
		Stdout:           stdout,
		Stderr:           stderr,
		StdoutIsTerminal: terminal,
		Version:          buildinfo.Version,
		Commit:           buildinfo.Commit,
		Date:             buildinfo.Date,
		Now:              time.Now,
		Interrupt:        ctx.Done(),
	}
}

var terminalDetector = isatty.IsTerminal

// isTerminal checks actual terminal state. /dev/null is a character device
// but is not an interactive terminal.
func isTerminal(f *os.File) bool {
	return f != nil && terminalDetector(f.Fd())
}
