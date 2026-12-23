import { h, Fragment } from "../jsx.ts";
import { Help, Icon } from "./kit.tsx";

export const AskAIButton = () => <button type="button" class="btn btn-primary ask-ai-open" data-ask-ai-open
  aria-haspopup="dialog" aria-controls="ask-ai" title="Ask AI (a)"><Icon name="sparkles" />Ask AI</button>;

// The command that starts or joins the person's own session in a terminal.
const ATTACH = "agent-bus cli";

// One scrolling thread with the question box under it. The help is the web
// face's own help button: its popup holds the examples and the terminal line.
export const AskAIPanel = ({ principal }: { principal: string }) => <dialog id="ask-ai" class="ask-ai" aria-labelledby="ask-ai-title" data-ask-ai-principal={principal}>
  <div class="ask-ai-heading">
    <h2 id="ask-ai-title">Ask AI</h2>
    <div class="ask-ai-heading-buttons">
      <button type="button" class="icon-btn" data-ask-ai-settings-toggle aria-label="Ask AI settings" title="Ask AI settings"
        aria-controls="ask-ai-settings" aria-expanded="false"><Icon name="settings" /></button>
      <button type="button" class="btn btn-ghost" data-ask-ai-clear-history>Clear history</button>
      <Help id="ask-ai-help" label="Help and examples" title="Ask AI" items={[
        "I act as you on the bus: I can look, explain this page and make changes for you.",
        <>Try: <em>List my agents.</em> <em>Why is this agent stopped?</em> <em>Configure Telegram for me.</em></>,
        <>Start or join this session in a terminal on the runner host: <span class="name-copy"><code>{ATTACH}</code><button type="button"
          class="copy-btn" data-copy={ATTACH} aria-label="Copy the terminal command"><Icon name="copy" /></button></span></>,
        <button type="button" class="btn btn-ghost" data-ask-ai-control="compact" hidden>Compact</button>,
      ]} />
      <form method="dialog">
        <button type="submit" class="icon-btn" aria-label="Close Ask AI" title="Close (Esc)"><Icon name="x" /></button>
      </form>
    </div>
  </div>
  <div class="ask-ai-settings" id="ask-ai-settings" hidden>
    <p class="ask-ai-status" data-ask-ai-health hidden></p>
    <div class="ask-ai-start" data-ask-ai-start hidden>
      <div class="ask-ai-runtime" data-ask-ai-runtime hidden>
        <label for="ask-ai-runtime">Runtime</label>
        <select id="ask-ai-runtime" aria-describedby="ask-ai-runtime-hint">
          <option value="">Use saved choice (Claude Code by default)</option>
        </select>
        <p class="ask-ai-status" id="ask-ai-runtime-hint">Your choice applies when you select Start or Restart.</p>
      </div>
      <button type="button" class="btn btn-ghost" data-ask-ai-control="open" hidden>Start</button>
      <button type="button" class="btn btn-ghost" data-ask-ai-control="reset" hidden>Restart</button>
    </div>
    <div class="ask-ai-confirm" data-ask-ai-confirm hidden>
      <p role="alert" data-ask-ai-confirm-text></p>
      <button type="button" class="btn btn-danger" data-ask-ai-confirm-yes>Restart and end this conversation</button>
      <button type="button" class="btn btn-ghost" data-ask-ai-confirm-no>Keep this conversation</button>
    </div>
  </div>
  <p class="ask-ai-status" data-ask-ai-status role="status"></p>
  <div class="ask-ai-messages" data-ask-ai-messages>
    <div class="ask-ai-thread" data-ask-ai-thread aria-live="polite"></div>
  </div>
  <p class="ask-ai-status" data-ask-ai-stream-status role="status" hidden></p>
  <form method="post" action="/ask-ai" data-ask-ai-form>
    <textarea id="ask-ai-prompt" name="prompt" rows="2" required maxlength="4000" aria-label="Your question" autofocus disabled></textarea>
    <label data-ask-ai-selection hidden><input type="checkbox" />Include selected page text</label>
    <div class="ask-ai-send-row">
      <button type="button" class="btn btn-ghost" data-ask-ai-stop hidden>Stop this question</button>
      <button type="submit" class="btn btn-primary" data-ask-ai-send title="Send (Ctrl+Enter, or ⌘+Enter on a Mac)" disabled>Send</button>
    </div>
  </form>
</dialog>;
