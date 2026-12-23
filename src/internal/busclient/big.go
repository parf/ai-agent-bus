package busclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c cancelOnClose) Close() error { err := c.ReadCloser.Close(); c.cancel(); return err }

// Stream is one call with bytes in its body or its answer, bounded by budget
// and not by the time limit of an ordinary call. The caller closes the answer.
func (c *Client) Stream(ctx context.Context, method, path string, q url.Values, body io.Reader, size int64, header map[string]string, budget time.Duration) (*http.Response, error) {
	if err := c.Ready(ctx); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	req, err := http.NewRequestWithContext(ctx, method, c.url(path, q), body)
	if err != nil {
		cancel()
		return nil, c.failed(err)
	}
	client := *c.http
	client.Timeout = 0
	if body != nil {
		req.ContentLength = size
		// Expect: 100-continue lets an early refusal arrive before the body is
		// sent, so a large put reports it rather than a reset connection.
		req.Header.Set("Expect", "100-continue")
		if t, ok := client.Transport.(*http.Transport); ok {
			t = t.Clone()
			t.ExpectContinueTimeout = 2 * time.Second
			defer t.CloseIdleConnections()
			client.Transport = t
		}
	}
	c.sign(req)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		cancel()
		return nil, c.failed(Unreachable{err})
	}
	resp.Body = cancelOnClose{resp.Body, cancel}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, c.refusal(HideInternal(out, resp.StatusCode), resp.StatusCode)
	}
	return resp, nil
}

// Big is what the daemon says of a stored value.
type Big struct {
	Record   string `json:"record"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
	Held     string `json:"held"`
	Expires  string `json:"expires"`
	Replaced bool   `json:"replaced"`
}

// PutBig stores size bytes of src, whose SHA-256 is sum in lower-case hex: the
// daemon refuses other bytes before it stores anything.
func (c *Client) PutBig(ctx context.Context, record, name string, src io.Reader, size int64, sum string, ttl time.Duration, memory bool) (Big, error) {
	resp, err := c.Stream(ctx, "PUT", "/bigfile", BigQuery(record, name, ttl, memory), src, size, BigHeader(sum), BigBudget(size, BigIdle))
	if err != nil {
		return Big{}, err
	}
	b, err := ReadPut(resp, sum)
	return b, c.failed(err)
}

func BigQuery(record, name string, ttl time.Duration, memory bool) url.Values {
	return url.Values{"record": {record}, "name": {name},
		"ttl": {strconv.FormatInt(int64(ttl/time.Second), 10)}, "memory": {strconv.FormatBool(memory)}}
}

func BigHeader(sum string) map[string]string {
	return map[string]string{"Content-Type": "application/octet-stream", "X-Bigfile-Sha256": sum}
}

// sumSaid is a sum as the daemon said it. Anything else it put there is not
// repeated: a reader of an answer does not know the token it must keep out.
func sumSaid(sum string) string {
	if raw, err := hex.DecodeString(sum); err != nil || len(raw) != sha256.Size {
		return "that is no SHA-256"
	}
	return sum
}

// ReadPut reads the answer to a put of bytes with that sum, and closes it.
func ReadPut(resp *http.Response, sum string) (Big, error) {
	defer resp.Body.Close()
	var b Big
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&b); err != nil {
		return b, fmt.Errorf("the put was sent but its answer was unreadable, so it may be stored: %v", err)
	}
	if b.SHA256 != sum {
		return b, fmt.Errorf("the daemon stored SHA-256 %s, this client sent %s", sumSaid(b.SHA256), sum)
	}
	return b, nil
}

// GetBig writes a value to dst. Until it returns without an error dst holds
// bytes nobody has verified: write to a place of your own and move it.
func (c *Client) GetBig(ctx context.Context, record, name string, dst io.Writer) (Big, error) {
	resp, err := c.Stream(ctx, "GET", "/bigfile", url.Values{"record": {record}, "name": {name}}, nil, 0, nil, BigBudget(0, BigIdle))
	if err != nil {
		return Big{}, err
	}
	b, err := ReadGet(resp, dst)
	b.Record, b.Name = record, name
	return b, c.failed(err)
}

// ReadGet copies the answer to a get into dst, checks it, and closes it.
func ReadGet(resp *http.Response, dst io.Writer) (Big, error) {
	defer resp.Body.Close()
	b := Big{SHA256: strings.ToLower(resp.Header.Get("X-Bigfile-Sha256")), Held: resp.Header.Get("X-Bigfile-Held"), Expires: resp.Header.Get("X-Bigfile-Expires")}
	if b.SHA256 == "" {
		return b, errors.New("the daemon sent the value without its SHA-256")
	}
	h := sha256.New()
	var err error
	if b.Size, err = io.Copy(io.MultiWriter(dst, h), io.LimitReader(resp.Body, BigMost+1)); err != nil {
		return b, Unreachable{err}
	}
	if resp.ContentLength >= 0 && b.Size != resp.ContentLength {
		return b, Unreachable{fmt.Errorf("the value ended after %d of %d bytes", b.Size, resp.ContentLength)}
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != b.SHA256 {
		return b, fmt.Errorf("the value's SHA-256 is %s, the daemon said %s; nothing was written", got, sumSaid(b.SHA256))
	}
	return b, nil
}
