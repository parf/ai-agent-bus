package main

import (
	"fmt"
	"net"
	"os/exec"
	"runtime"
	"strings"

	"github.com/parf/ai-agent-bus/internal/api"
)

type socketACLSetter interface {
	grant(path, account string) error
}

type darwinSocketACL struct {
	command func(name string, args ...string) ([]byte, error)
}

func (acl darwinSocketACL) grant(path, account string) error {
	output, err := acl.command("/bin/chmod", "+a", "user:"+account+" allow read,write", path)
	if err != nil {
		return fmt.Errorf("chmod ACL: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func platformSocketACL() socketACLSetter {
	if runtime.GOOS != "darwin" {
		return nil // Keep the platform's existing ownership change.
	}
	return darwinSocketACL{command: func(name string, args ...string) ([]byte, error) {
		return exec.Command(name, args...).CombinedOutput()
	}}
}

type accountSocket struct {
	path, name string
	listener   net.Listener
}

func listenAccountSockets(dir, owner string, accounts []account, acl socketACLSetter) ([]accountSocket, error) {
	sockets := make([]accountSocket, 0, len(accounts))
	for _, entry := range accounts {
		path := api.UserSocket(dir, entry.account)
		listener, err := entry.listen(path, acl)
		if err != nil {
			for _, opened := range sockets {
				opened.listener.Close()
			}
			return nil, fmt.Errorf("socket for %s: %w", entry.account, err)
		}
		name := "user:" + entry.name.String()
		// The bus child resolves the daemon Owner from the store after a transfer.
		if entry.account == owner {
			name = "owner:"
		}
		sockets = append(sockets, accountSocket{path: path, name: name, listener: listener})
	}
	return sockets, nil
}
