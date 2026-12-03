package askaiexec

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

const fixtureManagedJSON = `{"channelsEnabled":true,"allowedChannelPlugins":[{"marketplace":"agent-bus-local","plugin":"agent-bus"}]}`

func TestManagedSettingsMount(t *testing.T) {
	for _, tc := range []struct {
		name       string
		file       managedMetadata
		parent     managedMetadata
		missing    bool
		wantRefuse string
	}{
		{name: "absent", missing: true},
		{name: "trusted", file: managedMetadata{mode: 0644}},
		{name: "group-writable file", file: managedMetadata{mode: 0664}, wantRefuse: managedSettingsPath + " is group- or other-writable"},
		{name: "non-root file", file: managedMetadata{mode: 0644, uid: 1000}, wantRefuse: managedSettingsPath + " must be root-owned (uid 1000)"},
		{name: "file symlink", file: managedMetadata{mode: fs.ModeSymlink | 0777}, wantRefuse: "regular file without symlinks"},
		{name: "ancestor symlink", file: managedMetadata{mode: 0644}, parent: managedMetadata{mode: fs.ModeSymlink | 0777}, wantRefuse: "directory without symlinks"},
		{name: "writable ancestor", file: managedMetadata{mode: 0644}, parent: managedMetadata{mode: fs.ModeDir | 0777}, wantRefuse: "/etc/claude-code is group- or other-writable"},
		{name: "non-root ancestor", file: managedMetadata{mode: 0644}, parent: managedMetadata{mode: fs.ModeDir | 0755, uid: 1000}, wantRefuse: "/etc/claude-code must be root-owned"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stat := func(path string) (managedMetadata, error) {
				switch path {
				case managedSettingsPath:
					if tc.missing {
						return managedMetadata{}, fs.ErrNotExist
					}
					return tc.file, nil
				case filepath.Dir(managedSettingsPath):
					if tc.parent.mode != 0 {
						return tc.parent, nil
					}
				}
				return managedMetadata{mode: fs.ModeDir | 0755}, nil
			}
			mount, err := managedSettingsMount(managedSettingsPath, stat)
			switch {
			case tc.wantRefuse != "":
				if err == nil || !strings.Contains(err.Error(), tc.wantRefuse) || mount.Src != "" {
					t.Fatalf("unsafe managed settings must be refused with %q, got mount %+v and err %v", tc.wantRefuse, mount, err)
				}
			case tc.missing:
				if err != nil || mount.Src != "" {
					t.Fatalf("absent managed settings must be skipped, got mount %+v and err %v", mount, err)
				}
			default:
				if err != nil || mount.Src != managedSettingsPath || mount.Dst != managedSettingsPath {
					t.Fatalf("trusted managed settings must bind at the same path, got mount %+v and err %v", mount, err)
				}
			}
		})
	}
}
