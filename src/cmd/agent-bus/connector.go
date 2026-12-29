package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/launcher"
	"github.com/parf/ai-agent-bus/internal/lightclient/connector"
	clientlink "github.com/parf/ai-agent-bus/internal/lightclient/link"
)

// clientPlace is the directory that --dir names, or none. Place checks
// ownership and permissions on use.
func clientPlace(args []string) (clientlink.Place, error) {
	if len(args) == 0 {
		return clientlink.Place{}, nil
	}
	dir, ok := strings.CutPrefix(args[0], "--dir=")
	if len(args) != 1 || !ok || !filepath.IsAbs(dir) {
		return clientlink.Place{}, errors.New("expected only --dir=<absolute path>")
	}
	return clientlink.Place{Dir: filepath.Clean(dir)}, nil
}

func connectorConfig(args []string) (connector.Config, error) {
	place, err := clientPlace(args)
	if err != nil {
		return connector.Config{}, err
	}
	// Keep the original path across upgrades. A replaced executable may
	// later be reported as deleted by the operating system.
	exe, err := os.Executable()
	if err != nil {
		return connector.Config{}, err
	}
	command := []string{exe, "client-backend"}
	if place.Dir != "" {
		command = append(command, "--dir="+place.Dir)
	}
	return connector.Config{
		Place: place, Command: command,
		// The connector has a session token even if its environment has none.
		Discover: func() (string, error) { return api.DiscoverClientSocket(true) },
		Searched: api.SearchedSockets(os.Getenv),
	}, nil
}

func runConnector(args []string) error {
	if path, ask := os.LookupEnv("AGENT_BUS_ASK_AI_BRIDGE"); ask {
		return launcher.AskChannel(path, os.Stdin, os.Stdout)
	}
	if len(args) == 1 && args[0] == "--hands-over" { // a launcher asks whether this one hands messages to it
		_, err := os.Stdout.WriteString("yes\n")
		return err
	}
	config, err := connectorConfig(args)
	if err != nil {
		return err
	}
	return connector.Run(config)
}
