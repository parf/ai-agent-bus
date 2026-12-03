import { h, Fragment } from "../jsx.ts";
import { Icon } from "./kit.tsx";

export const AskAIButton = () => <button type="button" class="btn btn-primary ask-ai-open" data-ask-ai-open
  aria-haspopup="dialog" aria-controls="ask-ai"><Icon name="sparkles" />Ask AI</button>;

export const AskAIPanel = ({ signedIn }: { signedIn: boolean }) => <dialog id="ask-ai" class="ask-ai" aria-labelledby="ask-ai-title">
  <div class="ask-ai-heading">
    <h2 id="ask-ai-title">Ask AI</h2>
    <form method="dialog">
      <button type="submit" class="icon-btn" aria-label="Close Ask AI"><Icon name="x" /></button>
    </form>
  </div>
  {signedIn ? <>
    <p>I can explain the current page and answer questions about AgentBus setup.</p>
    <ul><li>Explain this page.</li><li>Why is this agent stopped?</li><li>How do I configure Telegram?</li></ul>
    <p class="ask-ai-status" data-ask-ai-health hidden></p>
    <div class="ask-ai-controls" data-ask-ai-controls hidden>
      <button type="button" class="btn btn-ghost" data-ask-ai-control="reset">New conversation</button>
      <button type="button" class="btn btn-ghost" data-ask-ai-control="compact">Compact</button>
    </div>
    <p class="ask-ai-status" data-ask-ai-status role="status"></p>
    <p class="ask-ai-status" data-ask-ai-stream-status role="status" hidden></p>
    <details data-ask-ai-audit-panel hidden>
      <summary>Recent questions</summary>
      <ul data-ask-ai-audit></ul>
    </details>
    <div class="ask-ai-messages" data-ask-ai-messages aria-live="polite"></div>
    <div data-ask-ai-proposal aria-live="polite"></div>
    <p data-ask-ai-proposal-result role="status" hidden></p>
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
    <form method="post" action="/ask-ai" data-ask-ai-form hidden>
      <p>To attach from the runner host, use <code>agent-bus cli</code>.</p>
      <label data-ask-ai-selection hidden><input type="checkbox" />Include selected page text</label>
      <label for="ask-ai-prompt">Your question</label>
      <textarea id="ask-ai-prompt" name="prompt" rows="3" required maxlength="4000"></textarea>
      <button type="submit" class="btn btn-primary" data-ask-ai-send>Send</button>
    </form>
  </> : <p><a href="/#signin-title" data-ask-ai-signin>Sign in</a> to ask about AgentBus.</p>}
</dialog>;
