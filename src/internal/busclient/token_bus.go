package busclient

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// TokenBusKey names the bus that a session's token is for. A launcher sets it
// beside the token, and the client libraries read it too
// (docs/06-launchers.md#a-program-with-a-client-library).
const TokenBusKey = "AGENT_BUS_TOKEN_BUS"

// TokenBus is TokenBusKey's value: the token's SHA-256 and the bus's address.
func TokenBus(token, addr string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:]) + " " + addr
}

// CheckTokenBus refuses to send the token that set, TokenBusKey's value, is about
// to another address than the one there. Addresses are compared as written.
func CheckTokenBus(set, token, addr string) error {
	_, bus, _ := strings.Cut(set, " ")
	if bus == "" || bus == addr || set != TokenBus(token, bus) {
		return nil
	}
	return fmt.Errorf("this token is for the session's bus %q, not for %q; nothing was sent. Use the session's address exactly as shown, or give the other bus's own token", bus, addr)
}
