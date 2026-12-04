//go:build linux || darwin

package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"syscall"

	"github.com/parf/ai-agent-bus/internal/askai"
	"golang.org/x/sys/unix"
)

const (
	askAIRuntimeFile       = "runtime.json"
	askAIRuntimeFileLimit  = 128
	askAIRuntimeEnv        = "AGENT_BUS_ASK_AI_RUNTIME"
	askAIRetiredRuntimeEnv = "AGENT_BUS_ASK_AI_RUNTIME is retired. Remove it from the runner's environment and use the Ask AI panel's runtime choice."
	askAIBadSavedRuntime   = "The saved Ask AI runtime is invalid. Choose a runtime again in the Ask AI panel."
	askAIRuntimeReadError  = "The Ask AI runtime choice could not be loaded. Check this runner's Ask AI state directory."
	askAIRuntimeWriteError = "The Ask AI runtime choice could not be saved. Check this runner's Ask AI state directory."
)

func prepareAskAIRuntime(requested askai.RuntimeChoice, stateDir func() (string, int, error),
	check func(askai.RuntimeChoice) error) (askai.RuntimeChoice, error) {
	if _, set := os.LookupEnv(askAIRuntimeEnv); set {
		return "", &askai.Prerequisite{Hint: askAIRetiredRuntimeEnv}
	}
	state, uid, err := stateDir()
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(state)
	if err != nil {
		return "", &askai.Prerequisite{Hint: askAIRuntimeReadError}
	}
	defer root.Close()
	return chooseAskAIRuntime(root, uid, requested, check)
}

func chooseAskAIRuntime(root *os.Root, uid int, requested askai.RuntimeChoice, check func(askai.RuntimeChoice) error) (askai.RuntimeChoice, error) {
	chosen := requested
	if chosen == "" {
		var err error
		chosen, err = readAskAIRuntime(root, uid)
		if err != nil {
			return "", &askai.Prerequisite{Hint: askAIBadSavedRuntime}
		}
	}
	if err := check(chosen); err != nil {
		if requested == "" && errors.Is(err, askai.ErrUnknownRuntime) {
			return "", &askai.Prerequisite{Hint: askAIBadSavedRuntime}
		}
		return "", &askai.Prerequisite{Hint: err.Error()}
	}
	if requested != "" {
		if err := saveAskAIRuntime(root, chosen); err != nil {
			return "", &askai.Prerequisite{Hint: askAIRuntimeWriteError}
		}
	}
	return chosen, nil
}

func readAskAIRuntime(root *os.Root, uid int) (askai.RuntimeChoice, error) {
	dir, err := root.Open(".")
	if err != nil {
		return "", err
	}
	defer dir.Close()
	// os.Root can follow links within the root. Open this one file without
	// following links, relative to the verified directory descriptor.
	fd, err := unix.Openat(int(dir.Fd()), askAIRuntimeFile, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrNotExist) {
		return askai.Claude, nil
	}
	if err != nil {
		return "", err
	}
	file := os.NewFile(uintptr(fd), askAIRuntimeFile)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(owner.Uid) != uid || info.Mode() != 0o600 || info.Size() > askAIRuntimeFileLimit {
		return "", errors.New("unsafe runtime choice file")
	}
	data, err := io.ReadAll(io.LimitReader(file, askAIRuntimeFileLimit+1))
	if err != nil {
		return "", err
	}
	var chosen askai.RuntimeChoice
	if len(data) > askAIRuntimeFileLimit || json.Unmarshal(data, &chosen) != nil {
		return "", errors.New("invalid runtime choice file")
	}
	return chosen, nil
}

func saveAskAIRuntime(root *os.Root, chosen askai.RuntimeChoice) error {
	data, err := json.Marshal(chosen)
	if err != nil {
		return err
	}
	temp := ".runtime-" + rand.Text()
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	err = file.Chmod(0o600)
	if err == nil {
		_, err = file.Write(append(data, '\n'))
	}
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	if err := root.Rename(temp, askAIRuntimeFile); err != nil {
		return err
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
