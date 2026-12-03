package askaiexec

// PrivateUmask is argv run with umask 077. An Ask AI runtime writes its own
// state into the dedicated profile, and the next start refuses a profile
// entry that group or others may write, so no child keeps the umask its
// runner was started with. Go has no per-child umask, and the runner's own
// is shared with every agent it starts.
func PrivateUmask(argv ...string) []string {
	return append([]string{"/bin/sh", "-c", `umask 077 && exec "$@"`, "sh"}, argv...)
}
