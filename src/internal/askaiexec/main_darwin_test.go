package askaiexec

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	if isUnconfinedFake() {
		runUnconfinedFake()
		return
	}
	os.Exit(m.Run())
}
