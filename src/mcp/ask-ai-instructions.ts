/** ab_call's default wait as the person (mcp/person.ts): an agent driven by an AI can take a minute,
 *  and the person sees nothing until the turn's whole answer, so no single call holds it for longer. */
export const PERSON_CALL_WAIT = "75s";

/** The client MCP's server name in an Ask AI session: the face as the person (mcp/person.ts). */
export const ASK_AI_CLIENT_SERVER = "agent-bus-ask-ai-client";

/** The variable that names the session's post socket (internal/askaiexec): with it, person mode offers the tool below. */
export const ASK_AI_POSTS_ENV = "AGENT_BUS_ASK_AI_POSTS";
/** The person-mode tool that shows a message in the person's panel. */
export const ASK_AI_POST_TOOL = "post_to_panel";
/** What names the tool wherever a session reads its rules: last, so that a runtime that cuts long text cuts nothing else. */
export const ASK_AI_POST_HINT = `When the person asks you to say, show, post or send something in Ask AI or in the panel, for example from the terminal, use the ${ASK_AI_POST_TOOL} tool of the ${ASK_AI_CLIENT_SERVER} MCP, when this session has it. ` +
  "A panel question is answered the usual way, never with it.";
