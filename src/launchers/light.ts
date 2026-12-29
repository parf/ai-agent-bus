/** Why a session's face is not running, when that is plain to see: the program
 *  the plugin's start line runs is not there. Else nothing. */
export function missingFace(compiled: boolean, face: string | undefined, path: string | undefined): string {
  const program = face === "light" ? "agent-bus" : compiled ? "agent-bus-mcp" : "bun";
  return Bun.which(program, { PATH: path ?? "" }) ? "" : ` (there is no ${program} on PATH that can run)`;
}
