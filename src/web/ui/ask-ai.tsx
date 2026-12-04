import { h } from "../jsx.ts";
import { Icon } from "./kit.tsx";

export const AskAIButton = () => <button type="button" class="btn btn-primary ask-ai-open" data-ask-ai-open
  aria-haspopup="dialog" aria-controls="ask-ai" title="Ask AI (a)"><Icon name="sparkles" />Ask AI</button>;

// One scrolling thread with the question box under it. The help is the
// thread's first message and scrolls away with it; (i) brings it back.
export const AskAIPanel = () => <dialog id="ask-ai" class="ask-ai" aria-labelledby="ask-ai-title">
  <div class="ask-ai-heading">
    <h2 id="ask-ai-title">Ask AI</h2>
    <div class="ask-ai-heading-buttons">
      <button type="button" class="icon-btn" data-ask-ai-help aria-label="Show help and examples" title="Help and examples">(i)</button>
      <form method="dialog">
        <button type="submit" class="icon-btn" aria-label="Close Ask AI" title="Close (Esc)"><Icon name="x" /></button>
      </form>
    </div>
  </div>
  <div class="ask-ai-messages" data-ask-ai-messages>
    <section class="ask-ai-msg agent ask-ai-help" data-ask-ai-help-message>
      <div class="ask-ai-msg-head">Ask AI</div>
      <p>I act as you on the bus: I can look, explain this page and make changes for you.</p>
      <ul><li>List my agents.</li><li>Why is this agent stopped?</li><li>Configure Telegram for me.</li></ul>
      <p>Start or join this session in a terminal on the runner host: <code>agent-bus cli</code></p>
      <button type="button" class="btn btn-ghost" data-ask-ai-control="compact" hidden>Compact</button>
    </section>
    <div class="ask-ai-thread" data-ask-ai-thread aria-live="polite"></div>
    <div data-ask-ai-proposal aria-live="polite"></div>
    <p data-ask-ai-proposal-result role="status" hidden></p>
  </div>
  <p class="ask-ai-status" data-ask-ai-health hidden></p>
  <p class="ask-ai-status" data-ask-ai-status role="status"></p>
  <button type="button" class="btn btn-ghost ask-ai-restart" data-ask-ai-control="reset" hidden>Start again</button>
  <p class="ask-ai-status" data-ask-ai-stream-status role="status" hidden></p>
  <template data-ask-ai-proposal-template>
    <section class="card ask-ai-proposal" aria-label="Proposed change">
      <p><strong data-ask-ai-proposal-title></strong> · <code data-ask-ai-proposal-target></code></p>
      <p data-ask-ai-proposal-effect hidden></p>
      <div class="actions">
        <button type="button" class="btn btn-primary" data-ask-ai-proposal-action="confirm-proposal">Confirm change</button>
        <button type="button" class="btn btn-ghost" data-ask-ai-proposal-action="dismiss-proposal">Dismiss</button>
      </div>
    </section>
  </template>
  <form method="post" action="/ask-ai" data-ask-ai-form>
    <textarea id="ask-ai-prompt" name="prompt" rows="2" required maxlength="4000" aria-label="Your question" autofocus disabled></textarea>
    <label data-ask-ai-selection hidden><input type="checkbox" />Include selected page text</label>
    <div class="ask-ai-send-row">
      <button type="submit" class="btn btn-primary" data-ask-ai-send title="Send (Ctrl+Enter, or ⌘+Enter on a Mac)" disabled>Send</button>
    </div>
  </form>
</dialog>;
