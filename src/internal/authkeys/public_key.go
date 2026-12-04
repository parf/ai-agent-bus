package authkeys

import (
	"crypto/elliptic"
	"encoding/base64"
	"errors"
	"math/bits"
	"strings"
)

// CanonicalPublicKey validates the wire format of one OpenSSH public key.
// It returns just the type and base64 data, without options or comments.
func CanonicalPublicKey(text string) (string, error) {
	key, err := SingleKey(text)
	if err != nil {
		return "", err
	}
	fields := strings.Fields(key)
	if len(fields) < 2 {
		return "", errors.New("expected one OpenSSH public key")
	}
	kind := fields[0]
	wire, err := base64.StdEncoding.Strict().DecodeString(fields[1])
	if err != nil {
		return "", errors.New("the public key is not base64")
	}
	wireKind, rest, ok := sshString(wire)
	if !ok || string(wireKind) != kind || !validPublicKeyFields(kind, rest) {
		return "", errors.New("invalid or unsupported OpenSSH public key")
	}
	return kind + " " + fields[1], nil
}

func validPublicKeyFields(kind string, wire []byte) bool {
	first, rest, ok := sshString(wire)
	if !ok {
		return false
	}
	if kind == "ssh-ed25519" {
		return len(first) == 32 && len(rest) == 0
	}
	second, tail, ok := sshString(rest)
	if !ok {
		return false
	}
	switch kind {
	case "ssh-rsa":
		return len(tail) == 0 && positiveSSHInteger(first) && len(first) <= 4 &&
			!(len(first) == 1 && first[0] < 3) && first[len(first)-1]&1 != 0 &&
			positiveSSHInteger(second) && sshIntegerBitLen(second) >= 1024 && second[len(second)-1]&1 != 0
	case "sk-ssh-ed25519@openssh.com":
		return len(tail) == 0 && len(first) == 32 && len(second) != 0
	case "sk-ecdsa-sha2-nistp256@openssh.com":
		app, remaining, ok := sshString(tail)
		return ok && len(app) > 0 && len(remaining) == 0 && validateECDSAPoint("nistp256", first, second)
	case "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521":
		return len(tail) == 0 && validateECDSAPoint(strings.TrimPrefix(kind, "ecdsa-sha2-"), first, second)
	}
	return false
}

func positiveSSHInteger(value []byte) bool {
	// An mpint is signed. A leading zero is used only when the next byte
	// would otherwise represent a negative value.
	if len(value) == 0 || value[0]&0x80 != 0 {
		return false
	}
	return value[0] != 0 || len(value) > 1 && value[1]&0x80 != 0
}

func sshIntegerBitLen(value []byte) int {
	if value[0] == 0 {
		value = value[1:]
	}
	return 8*(len(value)-1) + bits.Len8(value[0])
}

func validateECDSAPoint(name string, field, point []byte) bool {
	if name != string(field) {
		return false
	}
	var curve elliptic.Curve
	switch name {
	case "nistp256":
		curve = elliptic.P256()
	case "nistp384":
		curve = elliptic.P384()
	case "nistp521":
		curve = elliptic.P521()
	}
	if curve == nil {
		return false
	}
	x, _ := elliptic.Unmarshal(curve, point)
	return x != nil
}
