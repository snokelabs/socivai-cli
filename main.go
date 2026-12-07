// Command socivai is SociVai from the command line: every tool of the API is a command (see socivai help).
package main

import (
	"net/http"
	"os"
	"time"

	"golang.org/x/term"

	"github.com/snokelabs/socivai-cli/internal/cli"
)

func main() {
	env := &cli.TEnv{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv,
		Client: &http.Client{Timeout: 35 * time.Minute}}
	if fd := int(os.Stdin.Fd()); term.IsTerminal(fd) {
		env.ReadSecret = func() (string, error) {
			b, err := term.ReadPassword(fd)
			return string(b), err
		}
	}
	os.Exit(cli.Run(os.Args[1:], env))
}
