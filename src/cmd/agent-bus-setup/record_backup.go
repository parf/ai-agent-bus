package main

import (
	"github.com/parf/ai-agent-bus/internal/backup"
	"os"
	"path/filepath"
)

// Fresh installs use dirs; packaged upgrades add the same daemon-owned sibling
// without touching the root-owned stopped-daemon backup directory.
func recordBackupDirectory() error {
	if e := os.MkdirAll(backup.DefaultDirectory, 0700); e != nil {
		return e
	}
	if e := run("chown", svcAccount+":"+svcAccount, backup.DefaultDirectory); e != nil {
		return e
	}
	if e := os.Chmod(backup.DefaultDirectory, 0700); e != nil {
		return e
	}
	return installRecordBackupAccess(filepath.Join(filepath.Dir(unitPath), "agent-busd.service.d", "record-backups.conf"))
}

// No start limit either: at boot the daemon's address may appear after it does,
// and every start of a unit that wants the daemon counts towards the limit.
// It is here because an upgrade writes this file and leaves the unit alone.
const recordBackupAccess = "[Unit]\nStartLimitIntervalSec=0\n\n[Service]\nReadWritePaths=" + backup.DefaultDirectory + "\n"

func installRecordBackupAccess(path string) error {
	if e := os.MkdirAll(filepath.Dir(path), 0755); e != nil {
		return e
	}
	return os.WriteFile(path, []byte(recordBackupAccess), 0644)
}
