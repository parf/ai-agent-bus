package askaiexec

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"syscall"

	"github.com/parf/ai-agent-bus/internal/ports"
)

const managedSettingsPath = "/etc/claude-code/managed-settings.json"

type managedMetadata struct {
	mode fs.FileMode
	uid  uint32
}

func readManagedMetadata(path string) (managedMetadata, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return managedMetadata{}, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return managedMetadata{}, errors.New("file ownership is unavailable")
	}
	return managedMetadata{info.Mode(), stat.Uid}, nil
}

func managedSettingsMount(path string, read func(string) (managedMetadata, error)) (ports.Overlay, error) {
	entry, err := read(path)
	if errors.Is(err, fs.ErrNotExist) {
		log.Printf("Ask AI managed settings not mounted: %s is absent", path)
		return ports.Overlay{}, nil
	}
	if err != nil {
		return ports.Overlay{}, fmt.Errorf("reading Ask AI managed settings %s: %w", path, err)
	}
	if !entry.mode.IsRegular() {
		return ports.Overlay{}, fmt.Errorf("Ask AI managed settings %s must be a regular file without symlinks", path)
	}
	if err := checkManagedOwner(path, entry); err != nil {
		return ports.Overlay{}, err
	}

	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		parent, err := read(dir)
		if err != nil {
			return ports.Overlay{}, fmt.Errorf("checking Ask AI managed settings ancestor %s: %w", dir, err)
		}
		if !parent.mode.IsDir() {
			return ports.Overlay{}, fmt.Errorf("Ask AI managed settings ancestor %s must be a directory without symlinks", dir)
		}
		if err := checkManagedOwner(dir, parent); err != nil {
			return ports.Overlay{}, err
		}
		if dir == "/" {
			break
		}
	}
	return ports.Overlay{Src: path, Dst: managedSettingsPath}, nil
}

func checkManagedOwner(path string, entry managedMetadata) error {
	if entry.uid != 0 {
		return fmt.Errorf("Ask AI managed settings path %s must be root-owned (uid %d)", path, entry.uid)
	}
	if entry.mode.Perm()&0022 != 0 {
		return fmt.Errorf("Ask AI managed settings path %s is group- or other-writable", path)
	}
	return nil
}
