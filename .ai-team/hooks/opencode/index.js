// The rm guard for OpenCode 2: every shell command goes to ../rm-guard first, with the call Claude's hook sends.
// It holds no rule of its own. Setup, limits and the off switch: ../README.md.
import { spawn } from 'node:child_process'
import { fileURLToPath } from 'node:url'

const GUARD = fileURLToPath(new URL('../rm-guard', import.meta.url))
const LIMIT = 5000 // ms, as in the hook entry of a Claude role

// The guard's exit code and stderr, or why it has none. The role is read from the session's start folder, given as Claude gives it.
const ask = (command, directory) => new Promise((resolve) => {
  // Its own process group, so that a stop takes everything it started.
  const guard = spawn(GUARD, [], { cwd: '/', env: { ...process.env, CLAUDE_PROJECT_DIR: directory }, stdio: ['pipe', 'ignore', 'pipe'], detached: true })
  let said = ''
  const timer = setTimeout(() => {
    try { process.kill(-guard.pid, 'SIGKILL') } catch {}
    resolve({ failed: `no answer in ${LIMIT / 1000} s, stopped` })
  }, LIMIT)
  const end = (answer) => { clearTimeout(timer); resolve(answer) }
  guard.stderr.setEncoding('utf8').on('data', (text) => { said += text })
  guard.on('error', (error) => end({ failed: error.message }))
  guard.on('close', (code, signal) => end(code === 0 || code === 2 ? { code, said } : { failed: `it ended with ${signal ?? `exit ${code}`}` }))
  guard.stdin.on('error', () => {}) // it may end before it has read everything; its exit code tells
  guard.stdin.end(JSON.stringify({ tool_input: { command } }))
})

// A model may send an object as JSON text. OpenCode reads that first, but nothing promises that order.
// Any other text, such as a patch, carries no command.
const read = (value) => {
  while (typeof value === 'string') value = /^[\s"\\]*\{/.test(value) ? JSON.parse(value) : undefined
  return value
}

// The commands in a call. By the field, not the tool's name: OpenCode has several tools that run a command, and other
// names for one. A scheduled job has its command in `action`, and OpenCode runs it later without this hook.
const commands = (input) => {
  const call = read(input)
  let action
  try { action = read(call?.action) } catch {} // text with a brace, not JSON: no command for OpenCode either
  return [call?.command, action?.command].filter((command) => typeof command === 'string')
}

export default {
  id: 'ab-dvp.rm-guard',
  async setup(ctx) {
    await ctx.tool.hook('execute.before', async (event) => {
      const unchecked = (reason) => {
        const why = `rm-guard: the guard itself failed: ${reason}; the command was not checked`
        if (ctx.options?.onFailure === 'block') throw new Error(`${why} and is blocked. The off switch is in .ai-team/hooks/README.md.`)
        console.error(`${why} and runs`)
      }
      let found
      try { found = commands(event.input) } catch { return unchecked('the call is not readable') }
      for (const command of found) {
        const answer = await ask(command, ctx.location.directory)
        if (answer.code === 2) throw new Error(answer.said.trim() || 'rm-guard refused this command')
        if (answer.failed) unchecked(answer.failed)
      }
    })
  },
}
