// agent-bus token hands out a credential and does nothing else. It is what an
// ordinary user runs, and the forced command behind their key — the admin
// program is neither. See docs/07-setup.md#the-programs.
//
// Three ways in, one answer: the socket says who you are, an environment pair
// says it, or a key you hold proves it. The last one needs no sshd, which not
// every host runs. See docs/02-access.md#getting-a-token.
package tokencmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/user"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/display"
	"github.com/parf/ai-agent-bus/internal/keyproof"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/tlsdir"
	"github.com/parf/ai-agent-bus/internal/version"
)

// usage opens with the program and its version, like every agent-bus program.
var usage = "agent-bus token " + version.String + "\n\n" + display.ManText(usageText) + "\n\n" + display.Footer()

const usageText = `USAGE
  agent-bus token [<name>]

DESCRIPTION
  Get a credential to use the bus, or the TLS pin to trust this node. <name>
  is an optional User or #agent, with an optional realm; without it, use the
  login socket principal. Asking again reads the existing credential; --rotate
  creates a new one. --key proves possession with a private SSH key.
  --fingerprint prints the public TLS certificate pin instead of a credential.

OPTIONS
  --help  Show this command help
  --rotate  Rotate the credential
  --key=file  SSH private key (required value; for example ~/.ssh/id_ed25519)
  --fingerprint  Print the TLS certificate pin

NAMES
  With no name, use the login socket principal. A forced SSH command
  may request only its entitled principal's credential.

EXAMPLES
  agent-bus token > private.token
  agent-bus token --fingerprint

SEE ALSO
  ` + display.SourceURL + `/docs/01-identity-and-authority.md#names`

// Run is the token command only: SSH input is never a CLI verb.
func Run(args []string) error {
	if len(args) == 1 && args[0] == "--version" {
		fmt.Print(version.Text())
		return nil
	}
	if len(args) == 1 && args[0] == "--help" {
		fmt.Println(usage)
		return nil
	}
	return issue(args)
}

func issue(args []string) error {
	request := strings.Fields(os.Getenv("SSH_ORIGINAL_COMMAND"))
	if len(request) > 0 && request[0] == "token" {
		request = request[1:]
	}
	fingerprint := len(args) == 1 && args[0] == "--fingerprint"
	sshFingerprint := len(request) == 1 && request[0] == "--fingerprint"
	var entitled, asked, key string
	var rotate, sshRotate bool
	var err error
	if !fingerprint {
		entitled, rotate, key, err = parse(args)
		if err != nil {
			return err
		}
	}
	// Validate the entire SSH request before the public fingerprint branch too.
	if !sshFingerprint {
		asked, sshRotate, _, err = parse(request)
		if err != nil {
			return err
		}
	}
	if fingerprint && len(request) > 0 && !sshFingerprint {
		return fmt.Errorf("--fingerprint takes no other arguments")
	}
	if fingerprint || sshFingerprint {
		return printFingerprint()
	}
	rotate = rotate || sshRotate
	name := entitled
	switch {
	case entitled == "" && asked == "":
		name, err = loginPrincipal()
		if err != nil {
			return err
		}
	case entitled == "":
		name = asked
	case asked != "" && asked != entitled:
		return fmt.Errorf("this key may ask for %s, not %s", entitled, asked)
	}
	if _, err := protocol.ParseName(name); err != nil {
		return err
	}
	tok := ""
	if key == "" {
		tok, err = ask(name, rotate)
	} else {
		tok, err = prove(name, key)
		// Possession was just proved and the answer is the current credential,
		// so rotating is asked with it: --rotate means the same with or without --key.
		if err == nil && rotate {
			tok, err = askAs(name, true, tok)
		}
		// Asked by the key's name, not the caller's: no hint about the caller's rights belongs to it.
		if err != nil {
			err = errors.New(err.Error())
		}
	}
	if err != nil {
		return err
	}
	fmt.Println(tok)
	return nil
}

// The fingerprint is public, but reached only after validating all arguments.
func printFingerprint() error {
	cert, err := tlsdir.LoadCert(tlsdir.Installed())
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("this node has no TLS certificate: %w", err)
		}
		return fmt.Errorf("cannot read this node's TLS certificate: %w", err)
	}
	fmt.Println(tlsdir.Fingerprint(cert))
	return nil
}

// With no name, the caller is the login: the principal its login socket
// answers as, else the login account of this process's uid. Environment names
// never select a principal, and nothing is ever asked on the terminal.
func loginPrincipal() (string, error) {
	addr := os.Getenv("AGENT_BUS_ADDR")
	if err := api.ExplicitSocketMissing(addr); err != nil {
		return "", err
	}
	if addr == "" {
		var err error
		addr, err = api.DiscoverClientSocket(os.Getenv("AGENT_BUS_TOKEN") != "")
		if err != nil {
			return "", err
		}
	}
	if name, ok := socketPrincipal(addr); ok {
		return name, nil
	}
	current, err := user.Current()
	if err != nil || current.Username == "" {
		return "", errors.New("no name given and no login account found: pass <name>")
	}
	return current.Username, nil
}

func socketPrincipal(addr string) (string, bool) {
	if api.IsTCP(addr) || !api.IsUserSocket(addr) {
		return "", false
	}
	client, base := api.Dial(addr)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/status", nil)
	if err != nil {
		return "", false
	}
	if token := os.Getenv("AGENT_BUS_TOKEN"); token != "" {
		req.Header.Set(api.HeaderToken, token)
	}
	response, err := client.Do(req)
	if err != nil {
		return "", false
	}
	defer response.Body.Close()
	var status struct {
		You string `json:"you"`
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 65536)).Decode(&status) != nil {
		return "", false
	}
	if _, err := protocol.ParseName(status.You); err != nil {
		return "", false
	}
	return status.You, true
}

// parse reads a name and the two flags out of one argument list, whether it
// came from argv or from what SSH was asked for.
func parse(args []string) (name string, rotate bool, key string, err error) {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--rotate":
			rotate = true
		case strings.HasPrefix(a, "--key="):
			key = strings.TrimPrefix(a, "--key=")
			if key == "" {
				return "", false, "", fmt.Errorf("--key= needs a file")
			}
		case a == "--key":
			if i+1 >= len(args) || args[i+1] == "" || strings.HasPrefix(args[i+1], "-") {
				return "", false, "", fmt.Errorf("--key requires a file")
			}
			i++
			key = args[i]
		case strings.HasPrefix(a, "-"):
			return "", false, "", fmt.Errorf("no such option %q\n\n%s", a, usage)
		case name != "":
			return "", false, "", fmt.Errorf("one name, not two\n\n%s", usage)
		default:
			name = a
		}
	}
	return name, rotate, key, nil
}

// ask is the ordinary path: the socket says who you are, or a token you
// already hold does. See docs/02-access.md#what-a-call-carries.
func ask(name string, rotate bool) (string, error) {
	return askAs(name, rotate, os.Getenv("AGENT_BUS_TOKEN"))
}

// askAs is ask with the credential to present, which is not always the environment's.
func askAs(name string, rotate bool, token string) (string, error) {
	out, code, err := post("/token", map[string]any{"name": name, "rotate": rotate}, token)
	if err != nil {
		return "", err
	}
	if code >= 400 {
		return "", refusal(out, code)
	}
	return tokenIn(out)
}

// prove is the path that needs nothing already: the bus says what to sign and
// checks the answer against what the realm publishes, which is the same
// challenge enrolment asks. See docs/02-access.md#proving-possession.
func prove(name, key string) (string, error) {
	out, code, err := post("/enrol", map[string]string{"name": name}, os.Getenv("AGENT_BUS_TOKEN"))
	if err != nil {
		return "", err
	}
	if code >= 400 {
		return "", refusal(out, code)
	}
	var ask keyproof.Challenge
	if err := json.Unmarshal(out, &ask); err != nil {
		return "", err
	}
	if err := ask.Check(name); err != nil {
		return "", err
	}
	sig, err := keyproof.Sign(key, ask.Nonce)
	if err != nil {
		return "", err
	}
	out, code, err = post("/enrol", map[string]string{"nonce": ask.Nonce, "signature": sig}, os.Getenv("AGENT_BUS_TOKEN"))
	if err != nil {
		return "", err
	}
	if code >= 400 {
		return "", refusal(out, code)
	}
	return tokenIn(out)
}

// refusal says what the daemon answered, as it wrote it.
func refusal(out []byte, code int) error {
	body := strings.TrimSpace(string(out))
	return &busclient.Refusal{Status: code, Text: body, Body: body}
}

func tokenIn(out []byte) (string, error) {
	var got struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(out, &got); err != nil || got.Token == "" {
		return "", fmt.Errorf("no token in the answer")
	}
	return got.Token, nil
}

func post(path string, body any, token string) ([]byte, int, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, 0, err
	}
	addr := os.Getenv("AGENT_BUS_ADDR")
	if err := api.ExplicitSocketMissing(addr); err != nil {
		return nil, 0, err
	}
	if addr == "" {
		// The token presented here may come from a key proof. Auto-discovery
		// uses a trusted shared socket when presenting a token.
		addr, err = api.DiscoverClientSocket(token != "")
		if err != nil {
			return nil, 0, err
		}
	}
	client, base := api.Dial(addr)
	req, err := http.NewRequest("POST", base+path, bytes.NewReader(b))
	if err != nil {
		return nil, 0, err
	}
	// Sent when it is there. On your own socket it is not needed, and the key
	// path does not have one yet — that is what it is for.
	if token != "" {
		req.Header.Set(api.HeaderToken, token)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	return out, resp.StatusCode, err
}
