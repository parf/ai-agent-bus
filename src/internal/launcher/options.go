// Package launcher makes the decisions of an ab-claude start: its own flags,
// the account, which session it resumes with which arguments, the name a session
// gets by itself, and the settings, environment and bus tools of Claude. It also
// runs the session: its locks, its name on the bus, and Claude in the terminal
// (Claim.Begin, Foreground.Run). Until the Go launcher is complete the
// TypeScript one in src/launchers decides the same way, and testdata/examples.json
// holds what that one makes of each case.
package launcher

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// Options are the launcher's own flags. Claude never sees them.
type Options struct {
	Args        []string      // everything else before "--", in order
	Prompt      []string      // from the first "--" on, as it was given; no flag is read there
	Tags        []string      // with TagsSet, the tags to set; none clears them
	TagsSet     bool          // --tag was given; without it a record keeps its tags
	Description *string       // nil without --descr
	Restart     time.Duration // 0 without --restart
	TakeOver    bool
	Fresh       bool
}

// ParseOptions takes the launcher's own flags out of args, and the prompt
// behind "--" before it looks for any.
func ParseOptions(args []string) (Options, error) {
	var o Options
	if i := slices.Index(args, "--"); i >= 0 {
		args, o.Prompt = args[:i], args[i:]
	}
	var err error
	if args, err = o.tags(args); err != nil {
		return Options{}, err
	}
	if args, err = o.description(args); err != nil {
		return Options{}, err
	}
	if args, err = o.restart(args); err != nil {
		return Options{}, err
	}
	o.Args = []string{}
	for _, arg := range args {
		switch arg {
		case "--take-over":
			o.TakeOver = true
		case "--fresh":
			o.Fresh = true
		default:
			o.Args = append(o.Args, arg)
		}
	}
	return o, nil
}

// each hands every use of flag to use, and returns the other arguments. Without "=" the value is the next argument when next says so; ok
// is false when that is missing or a long option.
func each(args []string, flag string, next bool, use func(value string, ok bool) error) ([]string, error) {
	rest := []string{}
	for i := 0; i < len(args); i++ {
		value, ok := strings.CutPrefix(args[i], flag+"=")
		if !ok && args[i] != flag {
			rest = append(rest, args[i])
			continue
		}
		if !ok && next {
			i++
			if ok = i < len(args) && !strings.HasPrefix(args[i], "--"); ok {
				value = args[i]
			}
		}
		if err := use(value, ok); err != nil {
			return nil, err
		}
	}
	return rest, nil
}

func (o *Options) tags(args []string) ([]string, error) {
	return each(args, "--tag", true, func(value string, ok bool) error {
		if !ok {
			return errors.New("--tag needs a tag or comma list")
		}
		if o.TagsSet && (value == "" || len(o.Tags) == 0) {
			return errors.New("--tag '' cannot be combined with other --tag options")
		}
		o.TagsSet = true
		if value == "" {
			return nil
		}
		if err := protocol.CheckTagFilterSegments(value, "tag"); err != nil {
			return err
		}
		tags, err := protocol.NormalizeTags(append([]string{value}, o.Tags...))
		o.Tags = tags
		return err
	})
}

func (o *Options) description(args []string) ([]string, error) {
	return each(args, "--descr", true, func(value string, ok bool) error {
		if o.Description != nil {
			return errors.New("give --descr only once")
		}
		if !ok {
			return errors.New("--descr needs a short purpose")
		}
		value = strings.TrimSpace(value)
		o.Description = &value
		return nil
	})
}

var restartValue = regexp.MustCompile(`^[1-9][0-9]*m?$`)

func (o *Options) restart(args []string) ([]string, error) {
	return each(args, "--restart", false, func(value string, given bool) error {
		if o.Restart != 0 {
			return errors.New("give --restart only once")
		}
		if !given {
			value = "30"
		}
		if !restartValue.MatchString(value) {
			return errors.New("--restart expects positive seconds or minutes, e.g. --restart=10 or --restart=2m")
		}
		number, minutes := strings.CutSuffix(value, "m")
		unit := time.Second
		if minutes {
			unit = time.Minute
		}
		// The longest wait of the timer in the TypeScript launcher.
		const longest = (1<<31 - 1) * time.Millisecond
		n, err := strconv.ParseInt(number, 10, 64)
		if err != nil || n > int64(longest/unit) {
			return errors.New("--restart timeout is too large")
		}
		o.Restart = time.Duration(n) * unit
		return nil
	})
}
