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

export default {
  id: 'ab-dvp.rm-guard',
  async setup(ctx) {
    await ctx.tool.hook('execute.before', async (event) => {
      // By the field, not the tool's name: OpenCode has several tools that run a command, and other names for one.
      const command = event.input?.command
      if (typeof command !== 'string') return
      const answer = await ask(command, ctx.location.directory)
      if (answer.code === 2) throw new Error(answer.said.trim())
      if (!answer.failed) return
      const why = `rm-guard: the guard itself failed: ${answer.failed}; the command was not checked`
      if (ctx.options?.onFailure === 'block') throw new Error(`${why} and is blocked. The off switch is in .ai-team/hooks/README.md.`)
      console.error(`${why} and runs`)
    })
  },
}
