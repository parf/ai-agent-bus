package askai

import (
	"encoding/json"
	"errors"
	"slices"
)

// RuntimeChoice is the runtime named by a start request or saved preference.
type RuntimeChoice string

const (
	Claude   RuntimeChoice = "claude"
	Codex    RuntimeChoice = "codex"
	OpenCode RuntimeChoice = "opencode"
)

var (
	ErrUnknownRuntime  = errors.New("Unknown Ask AI runtime. Choose a runtime in the Ask AI panel.")
	errDisabledRuntime = errors.New("That Ask AI runtime is unavailable. Choose an enabled runtime in the Ask AI panel.")
)

func (r RuntimeChoice) known() bool {
	return r == Claude || r == Codex || r == OpenCode
}

func (r *RuntimeChoice) UnmarshalJSON(raw []byte) error {
	var name string
	if err := json.Unmarshal(raw, &name); err != nil || name == "" {
		return ErrUnknownRuntime
	}
	*r = RuntimeChoice(name)
	return nil
}

// EnabledRuntimes is the runner's start policy and the list offered to the face.
func EnabledRuntimes() []RuntimeChoice {
	return []RuntimeChoice{Claude, Codex, OpenCode}
}

func CheckRuntimeChoice(runtime RuntimeChoice) error {
	return CheckEnabledRuntime(runtime, EnabledRuntimes())
}

// CheckEnabledRuntime applies the same gate to requested and saved choices.
func CheckEnabledRuntime(runtime RuntimeChoice, enabled []RuntimeChoice) error {
	if !runtime.known() {
		return ErrUnknownRuntime
	}
	if !slices.Contains(enabled, runtime) {
		return errDisabledRuntime
	}
	return nil
}
