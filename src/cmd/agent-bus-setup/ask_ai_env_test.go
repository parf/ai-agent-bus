package main

import "os"

// Setup readies Ask AI in the person's Claude config, found through
// CLAUDE_CONFIG_DIR when it is set. A test's fake home must never reach the
// real config of the account running the tests.
func init() { os.Unsetenv("CLAUDE_CONFIG_DIR") }
