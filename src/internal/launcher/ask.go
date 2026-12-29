package launcher

import "os"

// Asked distinguishes a start the runner made from a nested shell.
func Asked() bool {
	return os.Getenv("AGENT_BUS_ASK_AI_BRIDGE") != "" && os.Getenv("ASK_AI_CLI") != "" && os.Getenv("AGENT_BUS_SESSION_FILE") == ""
}
