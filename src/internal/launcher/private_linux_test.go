package launcher

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

// A session's file and its forks' hold the proxy's password. Only the person can read
// them, whatever the umask, from the moment each is made and after each write. No mode is
// changed on the way, so the one at the end is the one each was made with.
func TestTheProxysPasswordIsInPrivateFilesOnly(t *testing.T) {
	defer syscall.Umask(syscall.Umask(0))
	o := newOffice(t)
	h, _ := o.renamable()
	env := maps.Clone(h.env)
	env[routeKey] = routeOf([]string{"HTTPS_PROXY=" + hiddenProxy + "p:1"}, "/work").Text()
	if err := os.Remove(h.File()); err != nil {
		t.Fatal(err)
	}
	watch, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(watch)
	if _, err := unix.InotifyAddWatch(watch, h.Dir, unix.IN_CREATE|unix.IN_ATTRIB|unix.IN_MOVE); err != nil {
		t.Fatal(err)
	}
	post := func(path, body string) func() {
		return func() {
			if status, said := h.post(path, "Bearer "+h.control.key, body); status != 200 {
				t.Fatal(path, status, said)
			}
		}
	}
	hold := func() {
		if err := h.Hold(h.known(), env); err != nil {
			t.Fatal(err)
		}
	}
	fork := filepath.Join(h.Dir, "fork-"+night+".json")
	for _, step := range []struct {
		what, file string
		do         func()
	}{
		{"the first write", h.File(), hold},
		{"the next write", h.File(), hold},
		{"a fork", fork, post("/fork", `{"id":"`+night+`"}`)},
		{"a rename", h.File(), post("/rename", `{"name":"Desk"}`)},
		{"a fork's name taken over", fork, func() {
			handsOver(t)
			next, err := OpenLocks(h.Bindings)
			if err != nil {
				t.Fatal(err)
			}
			defer next.Close()
			if taken, err := takeOver(t.Context(), next, filepath.Dir(h.Dir), mine+".job", func(string) {}); !taken || err != nil {
				t.Fatal(taken, err)
			}
		}},
	} {
		step.do()
		created, moved, anew := map[string]bool{}, map[uint32]bool{}, false
		events := make([]byte, 1<<16)
		n, err := unix.Read(watch, events)
		if err != nil {
			t.Fatalf("%s: no file was made: %v", step.what, err)
		}
		for at := 0; at < n; {
			event := (*unix.InotifyEvent)(unsafe.Pointer(&events[at]))
			name := strings.TrimRight(string(events[at+unix.SizeofInotifyEvent:at+unix.SizeofInotifyEvent+int(event.Len)]), "\x00")
			at += unix.SizeofInotifyEvent + int(event.Len)
			if event.Mask&unix.IN_ATTRIB != 0 {
				t.Errorf("%s: the mode of %s was changed after it was made", step.what, name)
			}
			switch {
			case event.Mask&unix.IN_CREATE != 0:
				created[name] = true
			case event.Mask&unix.IN_MOVED_FROM != 0:
				moved[event.Cookie] = created[name]
			case event.Mask&unix.IN_MOVED_TO != 0 && name == filepath.Base(step.file):
				anew = moved[event.Cookie]
			}
		}
		if !anew {
			t.Errorf("%s: %s is not a new file, made here and moved into place", step.what, filepath.Base(step.file))
		}
		if !strings.Contains(fileEnv(t, step.file)[routeKey], "hunter2") {
			t.Errorf("%s: the password is not there, so this shows nothing", step.what)
		}
		files, _ := os.ReadDir(h.Dir)
		for _, f := range files {
			if info, err := f.Info(); err != nil || info.Mode().Perm() != 0o600 {
				t.Errorf("%s: %s: %v, %v", step.what, f.Name(), info.Mode(), err)
			}
		}
	}
}
