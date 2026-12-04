package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Keep the entire tree behind a setup-owned 0700 directory until publication.
// Changing the copied home's owner must never expose a half-populated tree.
func stageDarwinState(source, parent, prefix string) (string, error) {
	stage, err := makeDarwinStateStage(parent, prefix)
	if err != nil {
		return "", err
	}
	private := filepath.Dir(stage)
	if err := copyDarwinState(source, stage); err != nil {
		_ = removeDarwinStateStage(private)
		return "", err
	}
	if err := syncDarwinStage(private); err != nil {
		_ = removeDarwinStateStage(private)
		return "", err
	}
	return stage, nil
}

func copyDarwinState(source, destination string) error {
	src, err := openDarwinDirectory(source)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := openDarwinDirectory(destination)
	if err != nil {
		return err
	}
	defer dst.Close()
	if err := verifyDarwinPrivateFD(dst, false); err != nil {
		return err
	}
	return copyDarwinStateDir(src, dst)
}

func copyDarwinStateDir(src, dst *os.File) error {
	entries, err := src.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := copyDarwinStateEntry(src, dst, entry.Name()); err != nil {
			return fmt.Errorf("copy daemon state %s: %w", filepath.Join(src.Name(), entry.Name()), err)
		}
	}
	return finishDarwinStateCopy(src, dst)
}

func copyDarwinStateEntry(src, dst *os.File, name string) error {
	info, err := darwinEntryInfo(src, name)
	if err != nil {
		return err
	}
	switch info.Mode & unix.S_IFMT {
	case unix.S_IFLNK:
		return copyDarwinStateLink(src, dst, name, info)
	case unix.S_IFDIR, unix.S_IFREG:
	default:
		return fmt.Errorf("refusing special file")
	}

	in, err := openDarwinAt(src, name, unix.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	opened, err := in.Stat()
	if err != nil {
		return err
	}
	if opened.IsDir() && info.Mode&unix.S_IFMT == unix.S_IFDIR {
		if err := makeDarwinStateDir(dst, name); err != nil {
			return err
		}
		out, err := openDarwinAt(dst, name, unix.O_RDONLY|unix.O_DIRECTORY, 0)
		if err != nil {
			return err
		}
		defer out.Close()
		return copyDarwinStateDir(in, out)
	}
	if !opened.Mode().IsRegular() || info.Mode&unix.S_IFMT != unix.S_IFREG {
		return fmt.Errorf("file type changed while opening")
	}
	out, err := openDarwinAt(dst, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return finishDarwinStateCopy(in, out)
}

func snapshotDarwinState(source, destination string) error {
	stage, err := stageDarwinState(source, filepath.Dir(destination), ".mac-snapshot-")
	if err != nil {
		return err
	}
	defer removeDarwinStateStage(filepath.Dir(stage))
	return publishDarwinSnapshot(stage, destination)
}
