package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/mackee/git-credential-github-apps/githubapps"
)

func main() {
	if err := run(os.Stdin, os.Stdout); err != nil {
		// git reads stdout as credentials, so errors go to stderr.
		fmt.Fprintf(os.Stderr, "[ERROR] %s\n", err)
		os.Exit(1)
	}
}

func run(stdin io.Reader, stdout io.Writer) error {
	runner, err := githubapps.ParseArgs()
	if errors.Is(err, githubapps.ErrShowHelp) {
		return nil
	}
	if err != nil {
		return err
	}

	args := runner.Args()
	if len(args) != 1 {
		return errors.New("unexpected args: need one operation, such as get")
	}
	operation := args[0]
	// gitcredentials(7): a helper should silently ignore other operations.
	if operation != "get" && operation != "erase" {
		return nil
	}

	input := &credentialInput{}
	if _, err := input.ReadFrom(stdin); err != nil {
		return err
	}
	// Print nothing for other hosts, so that git asks the next helper. Empty
	// username and password lines would count as an answer. Never send the
	// token over plain http.
	if input.host != runner.Hostname() || input.protocol != "https" {
		return nil
	}

	if operation == "erase" {
		return runner.Erase(input.password)
	}

	token, err := runner.Run(context.Background())
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "protocol=%s\nhost=%s\nusername=x-access-token\npassword=%s\n",
		input.protocol, input.host, token)
	return err
}

type credentialInput struct {
	host     string
	protocol string
	password string
}

func (c *credentialInput) ReadFrom(r io.Reader) (int64, error) {
	input := bufio.NewScanner(r)
	for input.Scan() && input.Text() != "" {
		key, value, ok := strings.Cut(input.Text(), "=")
		if !ok {
			// Do not print the line: it may hold a secret.
			return 0, errors.New("input text is invalid: a line has no \"=\"")
		}
		// git-credential(1): unrecognised attributes should be silently
		// discarded. New versions of git add them, such as capability[].
		switch key {
		case "host":
			c.host = value
		case "protocol":
			c.protocol = value
		case "password":
			c.password = value
		}
	}
	if err := input.Err(); err != nil {
		return 0, fmt.Errorf("fail to scan from reader: %w", err)
	}
	return 0, nil
}
