package launcher

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Claude's first questions are answered before it asks them, in the account's own
// files: the folder is trusted and a logged-in account's onboarding is complete
// (.claude.json), and the auto-mode notice is skipped (settings.json). Running
// sessions rewrite these files. So only the named keys change, a file is replaced
// whole, and a change that somebody makes meanwhile is not lost.

// ordered is a JSON object whose keys keep their order and whose values their text.
type ordered []member

type member struct {
	key   string
	value json.RawMessage
}

var errNoObject = errors.New("is not a JSON object")

func readObject(text []byte) (ordered, error) {
	from := json.NewDecoder(bytes.NewReader(text))
	if t, err := from.Token(); err != nil || t != json.Delim('{') || !json.Valid(text) {
		return nil, errNoObject
	}
	o := ordered{}
	for from.More() {
		key, err := from.Token()
		var value json.RawMessage
		if err == nil {
			err = from.Decode(&value)
		}
		if err != nil {
			return nil, errNoObject
		}
		o.set(key.(string), value)
	}
	return o, nil
}

func (o ordered) get(key string) json.RawMessage {
	for _, m := range o {
		if m.key == key {
			return m.value
		}
	}
	return nil
}

func (o *ordered) set(key string, value json.RawMessage) {
	for i := range *o {
		if (*o)[i].key == key {
			(*o)[i].value = value
			return
		}
	}
	*o = append(*o, member{key, value})
}

func (o ordered) text() json.RawMessage {
	out := bytes.NewBufferString("{")
	for i, m := range o {
		if i > 0 {
			out.WriteByte(',')
		}
		key := json.NewEncoder(out)
		key.SetEscapeHTML(false)
		_ = key.Encode(m.key)
		out.WriteByte(':')
		out.Write(m.value)
	}
	out.WriteByte('}')
	return out.Bytes()
}

var yes = json.RawMessage("true")

func isTrue(value json.RawMessage) bool { return string(value) == "true" }

// given says whether a value is there and counts for JavaScript, whose launcher asks so.
func given(value json.RawMessage) bool {
	switch string(value) {
	case "", "null", "false", "0", `""`:
		return false
	}
	return true
}

var errBusy = errors.New("kept changing")

// mergeFile changes keys of the JSON object in the file named. change edits it and
// says whether it changed anything. A missing file is made when create says so, but
// never its folder; else the error is fs.ErrNotExist. meanwhile is for a test: it is
// called when the new text is written and not yet in place.
func mergeFile(named string, create bool, change func(*ordered) (bool, error), meanwhile func()) (changed bool, err error) {
	for range 3 {
		file, err := filepath.EvalSymlinks(named) // a link stays, and is written where it points
		var before fs.FileInfo
		var text []byte
		switch {
		case err == nil:
			if before, err = os.Stat(file); err == nil {
				text, err = os.ReadFile(file)
			}
		case errors.Is(err, fs.ErrNotExist) && create:
			file, text, err = named, []byte("{}"), nil
		}
		if err != nil {
			return false, err
		}
		o, err := readObject(text)
		if err != nil {
			return false, err
		}
		if changed, err := change(&o); !changed || err != nil {
			return false, err
		}
		done, err := put(file, o, before, meanwhile)
		if done || err != nil {
			return done, err
		}
	}
	return false, errBusy
}

// put replaces file, which was before, or makes it. It says false when somebody else
// has written it meanwhile: then nothing has changed.
func put(file string, o ordered, before fs.FileInfo, meanwhile func()) (bool, error) {
	var text bytes.Buffer
	if err := json.Indent(&text, o.text(), "", "  "); err != nil {
		return false, err
	}
	temp := filepath.Join(filepath.Dir(file), "."+filepath.Base(file)+".ab-"+rand.Text())
	f, err := os.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return false, err
	}
	defer os.Remove(temp) // gone already when it took the file's place
	_, err = f.Write(text.Bytes())
	if err = errors.Join(err, f.Close()); err != nil {
		return false, err
	}
	if meanwhile != nil {
		meanwhile()
	}
	if before == nil {
		err := os.Link(temp, file) // unlike a rename it never replaces a file
		if errors.Is(err, fs.ErrExist) {
			return false, nil
		}
		return err == nil, err
	}
	now, err := os.Stat(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if err != nil || !os.SameFile(now, before) || !now.ModTime().Equal(before.ModTime()) || now.Size() != before.Size() {
		return false, nil
	}
	err = os.Rename(temp, file)
	return err == nil, err
}

// trustFolder marks cwd as trusted in Claude's .claude.json, and the onboarding of an
// account that is logged in as complete.
func trustFolder(file, cwd string, meanwhile func()) (trusted bool, err error) {
	changed, err := mergeFile(file, false, func(config *ordered) (bool, error) {
		trusted = false
		changed := false
		projects, project := ordered{}, ordered{}
		var err error
		if all := config.get("projects"); all != nil && string(all) != "null" {
			if projects, err = readObject(all); err != nil {
				return false, err
			}
		}
		if mine, err := readObject(projects.get(cwd)); err == nil {
			project = mine
		}
		if !isTrue(project.get("hasTrustDialogAccepted")) {
			project.set("hasTrustDialogAccepted", yes)
			projects.set(cwd, project.text())
			config.set("projects", projects.text())
			trusted, changed = true, true
		}
		if given(config.get("oauthAccount")) && !isTrue(config.get("hasCompletedOnboarding")) {
			config.set("hasCompletedOnboarding", yes)
			changed = true
		}
		return changed, nil
	}, meanwhile)
	return trusted && changed, err
}

// skipAutoModeNotice sets the one key by which Claude knows that its notice was seen.
func skipAutoModeNotice(file string, meanwhile func()) error {
	_, err := mergeFile(file, true, func(settings *ordered) (bool, error) {
		if isTrue(settings.get("skipAutoPermissionPrompt")) {
			return false, nil
		}
		settings.set("skipAutoPermissionPrompt", yes)
		return true, nil
	}, meanwhile)
	return err
}

// answerQuestions answers what Claude would ask at its first start in cwd. A failure
// only means that Claude asks. configDir is CLAUDE_CONFIG_DIR, or "".
func answerQuestions(configDir, home, cwd string, warn func(string)) {
	configDir = strings.TrimRight(configDir, "/")
	config := filepath.Join(home, ".claude.json")
	if configDir != "" {
		config = filepath.Join(configDir, ".claude.json")
	}
	trusted, err := trustFolder(config, cwd, nil)
	switch {
	case trusted:
		warn(Good(fmt.Sprintf("trusted %s in %s", cwd, config)))
	case errors.Is(err, fs.ErrNotExist): // Claude's own first run writes it
		warn(Good(fmt.Sprintf("no %s yet: Claude asks once whether to trust this folder", config)))
	case errors.Is(err, errNoObject):
		warn(config + " is not a JSON object; left as is, so Claude may ask whether to trust this folder")
	case errors.Is(err, errBusy):
		warn(config + " kept changing; this folder is not marked trusted, so Claude may ask")
	case err != nil:
		warn(fmt.Sprintf("could not mark this folder trusted: %v", err))
	}
	settings := filepath.Join(ConfigHome(configDir, home), "settings.json")
	switch err := skipAutoModeNotice(settings, nil); {
	case err == nil || errors.Is(err, fs.ErrNotExist): // an account without a home yet
	case errors.Is(err, errNoObject):
		warn(settings + " is not a JSON object; left as is, so Claude may show its auto-mode notice")
	case errors.Is(err, errBusy):
		warn(settings + " kept changing; Claude may show its auto-mode notice")
	default:
		warn(fmt.Sprintf("could not skip Claude's auto-mode notice: %v", err))
	}
}
