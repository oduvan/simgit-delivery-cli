// Command delivery is the CLI of the game Delivery: it controls a company in a live city from a
// terminal, and runs a city on this machine. See README.md.
package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"runtime/debug"
	"syscall"

	"golang.org/x/term"

	"github.com/oduvan/simgit-delivery-cli/internal/cli"
)

// version is set when a release is built.
var version string

func main() { os.Exit(run()) }

func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	app := &cli.App{In: os.Stdin, Out: os.Stdout, Err: os.Stderr, Env: os.Getenv, Version: named(), Environ: os.Environ(), Browser: browser}
	if err := app.Paths(); err != nil {
		fmt.Fprintln(os.Stderr, "delivery: this system does not say where a program keeps its files:", err)
		return cli.Broke
	}
	if in := int(os.Stdin.Fd()); term.IsTerminal(in) {
		app.Secret = func() (string, error) { return secret(ctx, in) }
	}
	return app.Run(ctx, os.Args[1:])
}

// secret reads a line from the terminal without showing it. When the player presses Ctrl-C, the
// terminal shows again what is typed.
func secret(ctx context.Context, in int) (string, error) {
	before, err := term.GetState(in)
	if err != nil {
		return "", err
	}
	type line struct {
		text []byte
		err  error
	}
	read := make(chan line, 1)
	go func() {
		text, err := term.ReadPassword(in)
		read <- line{text, err}
	}()
	select {
	case l := <-read:
		return string(l.text), l.err
	case <-ctx.Done():
		_ = term.Restore(in, before)
		return "", ctx.Err()
	}
}

// browser opens a page in the player's browser.
func browser(address string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", address).Run()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", address).Run()
	}
	return exec.Command("xdg-open", address).Run()
}

func named() string {
	if version != "" {
		return version
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" {
			return "built from " + s.Value[:min(12, len(s.Value))]
		}
	}
	return info.Main.Version
}
