package authkeys

import (
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"
)

func TestCanonicalPublicKeyValidatesKnownWireFormats(t *testing.T) {
	makeKey := func(kind string, parts ...[]byte) string {
		var data []byte
		for _, part := range append([][]byte{[]byte(kind)}, parts...) {
			data = binary.BigEndian.AppendUint32(data, uint32(len(part)))
			data = append(data, part...)
		}
		return kind + " " + base64.StdEncoding.EncodeToString(data)
	}
	curve := elliptic.P256()
	x, y := curve.ScalarBaseMult([]byte{1})
	point := elliptic.Marshal(curve, x, y)
	rsaKey, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	modulus := append([]byte{0}, rsaKey.N.Bytes()...)
	for _, line := range []string{
		Key(t),
		makeKey("ssh-rsa", []byte{1, 0, 1}, modulus),
		makeKey("ecdsa-sha2-nistp256", []byte("nistp256"), point),
		makeKey("sk-ssh-ed25519@openssh.com", make([]byte, 32), []byte("ssh:")),
		makeKey("sk-ecdsa-sha2-nistp256@openssh.com", []byte("nistp256"), point, []byte("ssh:")),
	} {
		if got, err := CanonicalPublicKey(line + " a comment\n"); err != nil || got != line {
			t.Fatalf("canonical key = %q, %v, want %q", got, err, line)
		}
	}
	for _, line := range []string{
		makeKey("ssh-rsa", []byte{1}, modulus),
		makeKey("ssh-rsa", []byte{1, 0, 1}, []byte{0, 0x81, 0x33}),
		makeKey("ecdsa-sha2-nistp256", []byte("nistp256"), elliptic.MarshalCompressed(curve, x, y)),
		makeKey("ssh-rsa", []byte{3}, []byte{0, 11}),
		makeKey("ecdsa-sha2-nistp256", []byte("nistp384"), point),
		makeKey("ecdsa-sha2-nistp256", []byte("nistp256"), []byte{4, 0}),
		makeKey("sk-ssh-ed25519@openssh.com", make([]byte, 32), nil),
		makeKey("ssh-unknown", []byte{3}, []byte{17}),
		"ssh-rsa " + strings.Fields(Key(t))[1],
		"command=fixture " + Key(t),
		Key(t) + "\n" + Key(t),
	} {
		if got, err := CanonicalPublicKey(line); err == nil || got != "" {
			t.Fatalf("accepted invalid public key %q: %q, %v", line, got, err)
		}
	}
}
