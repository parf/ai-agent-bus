package envfile

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The shared data is also consumed by core, runner and other-language readers.
func TestENVConformanceCases(t *testing.T) {
	b, err := os.ReadFile("testdata/common.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Source string
		Want         []Var
		Line         int
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			got, err := Parse([]byte(c.Source))
			if c.Line == 0 {
				if err != nil || !reflect.DeepEqual(got, c.Want) {
					t.Fatalf("got %#v, %v; want %#v", got, err, c.Want)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("line %d", c.Line)) {
				t.Fatalf("wanted safe refusal on line %d, got %v", c.Line, err)
			}
			if strings.Contains(err.Error(), "PRIVATE_SENTINEL") {
				t.Fatal("a refused input was echoed")
			}
			if got != nil {
				t.Fatal("a refused file returned partial assignments")
			}
		})
	}
}

// A secret is parsed under the bus lock on every write and at every start.
// Quadrupling its size should take about four times the CPU time, with room
// below the sixteenfold increase a quadratic scan would cause.
func TestParsingALargeFileStaysLinear(t *testing.T) {
	const child = "ENVFILE_SCALING_CHILD"
	const batch, size, scale, limit = 12, 2 << 10, 4, 8
	if os.Getenv(child) == "1" {
		src, err := io.ReadAll(os.Stdin)
		if err != nil {
			t.Fatal(err)
		}
		for range batch {
			if _, err := Parse(src); err != nil {
				t.Fatal(err)
			}
		}
		return
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for name, line := range map[string]string{
		"unclosed line-start quotes": "'x\u2028",
		"many assignments":           "A=b\n",
		"unclosed opening quotes":    "A='x\n",
	} {
		took := func(n int) time.Duration {
			src := strings.Repeat(line, n)
			if name == "unclosed line-start quotes" {
				src = "A=" + src + "y\n"
			}
			// Isolate the batch so pausing this child doesn't count as parser time.
			cmd := exec.Command(exe, "-test.run=^TestParsingALargeFileStaysLinear$")
			// A race-enabled child otherwise sleeps a second at exit.
			cmd.Env = append(os.Environ(), child+"=1", "GOMAXPROCS=1", "GORACE=atexit_sleep_ms=0")
			cmd.Stdin = strings.NewReader(src)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v\n%s", name, err, out)
			}
			return cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()
		}
		small, large := took(size), took(scale*size)
		ratio := float64(large) / float64(small)
		if large > limit*small {
			t.Errorf("%s: %dx the input took %.2fx the CPU time (%v, %v), limit %dx", name, scale, ratio, small, large, limit)
		} else {
			t.Logf("%s: %dx the input took %.2fx the CPU time", name, scale, ratio)
		}
	}
}

// Both implementations consume the same vectors; a Python divergence fails
// the normal Go parser suite too, rather than silently defining a dialect.
func TestPythonENVConformanceUsesTheSameVectors(t *testing.T) {
	cmd := exec.Command("python3", "-B", "-m", "unittest", "discover", "-s", "../../agents/shared", "-p", "test_envfile.py")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Python envfile conformance: %v\n%s", err, out)
	}
}
