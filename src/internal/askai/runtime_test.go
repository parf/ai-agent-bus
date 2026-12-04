package askai

import (
	"errors"
	"testing"
)

func TestDecodeRuntimeChoiceUsesEnabledList(t *testing.T) {
	enabled := []RuntimeChoice{Claude}
	for _, tc := range []struct {
		action, runtime string
		want            error
	}{
		{"open", "claude", nil},
		{"open", "codex", errDisabledRuntime},
		{"reset", "opencode", errDisabledRuntime},
		{"open", "gemini", ErrUnknownRuntime},
	} {
		body := `ask-ai {"action":"` + tc.action + `","runtime":"` + tc.runtime + `"}`
		if request, err := decodeRequest(body, enabled); !errors.Is(err, tc.want) || (tc.want == nil && request.Runtime != RuntimeChoice(tc.runtime)) {
			t.Errorf("%s %s got %+v, %v, want runtime or refusal %v", tc.action, tc.runtime, request, err, tc.want)
		}
	}
	for _, name := range []RuntimeChoice{Claude, Codex, OpenCode} {
		body := `ask-ai {"action":"open","runtime":"` + string(name) + `"}`
		if request, err := Decode(body); err != nil || request.Runtime != name {
			t.Errorf("enabled runtime %q got %+v, %v", name, request, err)
		}
	}
}
