// The page frame: head, sidebar, top bar, main and footer. Every page is one
// document built here; a signed-out page gets the frame without navigation.
import { h, Fragment, type Child, Html, render } from "../jsx.ts";
import type { Ctx, Identity } from "../ctx.ts";
import type { buildLocal } from "../assets.ts";
import { AskAIButton, AskAIPanel } from "./ask-ai.tsx";
import { DocumentationLinks } from "./documentation.tsx";
import { Icon, Logo, Avatar } from "./kit.tsx";
import { COPYRIGHT } from "../version.ts";
import { generated } from "../format.ts";

export type Section = "overview" | "agents" | "services" | "queues" | "pubsub" | "resources" | "locks" | "kv" | "crons" | "ats" | "runners" | "kind:group" | "groups" | "activity" | "diagnostics" | "logs" | "bus" | "account" | "";

export const NAV: { key: Section; label: string; href: string; icon: string; keys: string }[] = [
  { key: "overview", label: "Overview", href: "/", icon: "layout-dashboard", keys: "g o" },
  { key: "kind:group", label: "Users", href: "/users", icon: "kind:user", keys: "g u" },
  { key: "groups", label: "Groups", href: "/groups", icon: "kind:group", keys: "g g" },
  { key: "agents", label: "Agents", href: "/agents", icon: "kind:agent", keys: "g a" },
  { key: "services", label: "Services", href: "/services", icon: "kind:service", keys: "g s" },
  { key: "queues", label: "Queues", href: "/queues", icon: "kind:queue", keys: "g q" },
  { key: "pubsub", label: "PubSub", href: "/pubsub", icon: "kind:pubsub", keys: "g p" },
  { key: "resources", label: "Resources", href: "/resources", icon: "kind:resource", keys: "g r" },
  { key: "runners", label: "Runners", href: "/runners", icon: "server", keys: "g n" },
  { key: "locks", label: "Locks", href: "/locks", icon: "lock", keys: "g l" },
  { key: "kv", label: "KV", href: "/kv", icon: "database", keys: "g k" },
  { key: "crons", label: "Crons", href: "/crons", icon: "repeat", keys: "g c" },
  { key: "ats", label: "Ats", href: "/ats", icon: "alarm-clock", keys: "g i" },
  { key: "logs", label: "Logs", href: "/logs", icon: "scroll-text", keys: "g e" },
  { key: "activity", label: "Activity", href: "/activity", icon: "activity", keys: "g t" },
  { key: "diagnostics", label: "Diagnostics", href: "/diagnostics", icon: "scan-search", keys: "g d" },
];

export type Assets = ReturnType<typeof buildLocal>;
let ASSETS: Assets;
export const setAssets = (a: Assets) => { ASSETS = a; };
export const assets = () => ASSETS;

export type PageOptions = {
  title: string;
  section?: Section;
  you?: string;               // signed in: the account name (may be empty when status failed)
  signedIn?: boolean;
  charts?: boolean;           // load uPlot
  bodyClass?: string;
  flash?: string;
  personal?: boolean;         // the Personal filter is on: the kind links keep it
};

const Brand = ({ id }: { id: Identity | null }) => <a class="brand" href="/" aria-label="agent-bus home">
  <Logo />
  <span class="brand-text">
    <strong>AgentBus</strong>
    {id ? <span class="brand-meta">
      {id.version ? <span class="build-tip" tabindex="0" title={id.build_info ? `Build daemon ${id.build_info}` : undefined}>v{id.version}</span> : <span>v unavailable</span>}
      <span class="host">@ {id.host || "host unavailable"}</span>
    </span> : <span class="brand-meta">node unavailable</span>}
  </span>
</a>;

/** The kind sections, which carry the Personal filter from one to the next. */
const KIND_SECTIONS = new Set<Section>(["agents", "services", "queues", "pubsub", "resources", "groups"]);

const Sidebar = ({ section, id, personal, busSetup }: { section: Section; id: Identity | null; personal?: boolean; busSetup?: boolean }) => <aside class="sidebar" aria-label="Sections">
  <Brand id={id} />
  <nav class="side-nav" aria-label="sections">
    {NAV.map(n => {
      const keep = personal && KIND_SECTIONS.has(n.key);
      return <a href={keep ? `${n.href}?tag=personal` : n.href} class={`side-link ${keep ? "personal" : ""}`} aria-current={n.key === section ? "page" : undefined} data-keys={n.keys}>
        <Icon name={n.icon} /><span class="side-label">{n.label}</span>{keep ? <Icon name="lock" label="Personal" className="side-lock" /> : null}
      </a>;
    })}
    {busSetup ? <a href="/agent/edit?name=%23bus" class="side-link" aria-current={section === "bus" ? "page" : undefined}>
      <Icon name="settings" /><span class="side-label">Bus setup</span>
    </a> : null}
  </nav>
  <div class="side-foot">
    <button type="button" class="side-collapse" data-action="collapse" aria-label="Collapse the sidebar"><Icon name="panel-left" /><span class="side-label">Collapse</span></button>
  </div>
</aside>;

const Topbar = ({ you, section, showAskAI }: { you: string; section: Section; showAskAI: boolean }) => <header class="topbar" aria-label="Site header">
  <button type="button" class="icon-btn menu-btn" data-action="drawer" aria-label="Open navigation"><Icon name="menu" /></button>
  <button type="button" class="search-btn" data-action="palette" aria-label="Search records, users and pages">
    <Icon name="search" /><span>Jump to…</span><kbd>⌘K</kbd>
  </button>
  <div class="topbar-right">
    <button type="button" class="icon-btn theme-btn" data-action="theme" aria-label="Switch theme"><Icon name="sun" className="when-dark" /><Icon name="moon" className="when-light" /></button>
    <form method="post" action="/signout" class="who">
      <a class="account-link" href="/account" aria-current={section === "account" ? "page" : undefined}>
        <Avatar name={you || "?"} size="sm" /><code>{you || "account"}</code>
      </a>
      <button type="submit" class="icon-btn" aria-label="Sign out" data-tooltip="Sign out"><Icon name="log-out" /></button>
    </form>
    {showAskAI ? <AskAIButton /> : null}
  </div>
</header>;

const Footer = ({ id, at }: { id: Identity | null; at: Date }) => <footer class="site-footer" aria-label="Node and build information">
  {id ? <>
    <span>Owner <code>{id.owner || "unavailable"}</code></span>
    <span>Uptime {id.up || "unavailable"}</span>
  </> : <span>Node information unavailable</span>}
  <span>Generated {generated(at)}</span>
  <span>{COPYRIGHT}</span>
</footer>;

function head(o: PageOptions) {
  const a = ASSETS;
  return <head>
    <meta charset="utf-8" />
    <meta name="viewport" content="width=device-width,initial-scale=1" />
    <meta name="color-scheme" content="dark light" />
    <title>{o.title} · agent-bus</title>
    <link rel="icon" href={a.favicon.href ?? a.favicon.path} type="image/svg+xml" />
    <link rel="stylesheet" href={a.css.path} />
    <script defer src={assets().lucide.path}></script>
    {o.charts ? <script defer src={a.uplot.path}></script> : null}
    <script defer src={a.js.path}></script>
  </head>;
}

/** The theme the visitor chose; anything but these two follows the system. */
export function theme(ctx: Ctx): "dark" | "light" | undefined {
  const t = ctx.cookies["ab_theme"];
  return t === "dark" || t === "light" ? t : undefined;
}

/** Success messages a 303 may carry to the next page, by key; nothing else is ever shown. */
export const FLASH: Record<string, string> = {
  registered: "Registered.", saved: "Settings saved.", configured: "Configuration replaced.", deactivated: "Deactivated.", retired: "Retired.", "retired-agent": "Retired; its credential is revoked.",
  reactivated: "Reactivated.", transferred: "Ownership transferred.", removed: "Registration removed.", unsubscribed: "Your inbox is off the list.",
  "profile-saved": "Profile saved.", "user-created": "User registered.", "user-created-key": "User registered with an SSH key.", "ssh-key-added": "SSH key added.", "ssh-key-replaced": "SSH key replaced; the old key no longer works.",
  "user-deactivated": "User deactivated.", "user-reactivated": "User reactivated.", "credential-removed": "Credential removed.",
  "group-saved": "Group saved.", "group-registered": "Group registered.", "github-refreshed": "GitHub profile refreshed.",
  "email-saved": "Email saved.",
  "lock-released": "Lock released.", "kv-saved": "Value saved.", "kv-deleted": "Value deleted.", "bigfile-deleted": "Bigfile deleted.", "lock-force-released": "Lock released by force; the audit log records it.",
  "schedule-added": "Schedule added.", "schedule-added-near-cap": "Schedule added; its holder is at 80 % of a schedule cap.",
  "schedule-enabled": "Schedule enabled; it now sends on your behalf.", "schedule-disabled": "Schedule disabled.", "schedule-saved": "Schedule saved; it now sends on your behalf.", "schedule-deleted": "Schedule deleted.",
  "schedule-run-sent": "Fired now: sent.", "schedule-run-admission_refused": "Fired now: the target refused it.",
  "schedule-run-target_gone": "Fired now: the target is gone.", "schedule-run-send_refused": "Fired now: the send was refused.",
  "schedule-run-send_unknown": "Fired now: whether it was sent is unknown.", "schedule-run-late": "Fired now: skipped as too late.",
  "schedule-run-other": "Fired now; see its outcomes.",
};

export async function respond(ctx: Ctx, o: PageOptions, body: Child, status = 200): Promise<Response> {
  const key = ctx.cookies["ab_flash"];
  if (key) ctx.setCookies.push(`ab_flash=; Path=/; HttpOnly; SameSite=Strict; Max-Age=0${ctx.tls ? "; Secure" : ""}`);
  const flash = o.flash ?? (key ? FLASH[key] : undefined);
  const res = new Response(await page(ctx, { ...o, flash }, body), { status, headers: { "Content-Type": "text/html; charset=utf-8" } });
  for (const c of ctx.setCookies) res.headers.append("Set-Cookie", c);
  return res;
}

/** 303 to a page that shows one allowlisted success message once. */
export function flashRedirect(ctx: Ctx, to: string, key: keyof typeof FLASH): Response {
  const res = new Response(null, { status: 303, headers: { Location: to } });
  res.headers.append("Set-Cookie", `ab_flash=${key}; Path=/; HttpOnly; SameSite=Strict; Max-Age=60${ctx.tls ? "; Secure" : ""}`);
  return res;
}

/** How long the frame waits for the node's identity and the visitor's status:
 *  a slow daemon leaves the frame without them rather than holding the page. */
export const FRAME_WAIT_MS = 3000;

/** p's value, or undefined when it fails or takes longer than ms. */
function within<T>(p: Promise<T>, ms: number): Promise<T | undefined> {
  return new Promise(resolve => {
    const t = setTimeout(() => resolve(undefined), ms);
    p.then(v => { clearTimeout(t); resolve(v); }, () => { clearTimeout(t); resolve(undefined); });
  });
}

export async function page(ctx: Ctx, o: PageOptions, body: Child): Promise<string> {
  const signedIn = o.signedIn ?? false;
  const [found, status] = await Promise.all([within(ctx.identity(), FRAME_WAIT_MS), signedIn ? within(ctx.status(), FRAME_WAIT_MS) : undefined]);
  const id = found ?? null;
  const showAskAI = !!status?.you;
  // The bus setup is the daemon Owner's alone, so only they get its link.
  const busSetup = !!status?.daemon_owner;
  const doc = <html lang="en" data-theme={theme(ctx)} data-sidebar={ctx.cookies["ab_sidebar"] === "collapsed" ? "collapsed" : undefined}>
    {head(o)}
    <body class={`${signedIn ? "app" : "bare"} ${o.bodyClass ?? ""}`}>
      <a class="skip-link" href="#main">Skip to main content</a>
      {signedIn ? <Sidebar section={o.section ?? ""} id={id} personal={o.personal} busSetup={busSetup} /> : null}
      <div class="shell">
        {signedIn ? <Topbar you={o.you || status?.you || ""} section={o.section ?? ""} showAskAI={showAskAI} /> : <header class="topbar bare-top" aria-label="Site header"><Brand id={id} />
          <button type="button" class="icon-btn theme-btn" data-action="theme" aria-label="Switch theme"><Icon name="sun" className="when-dark" /><Icon name="moon" className="when-light" /></button></header>}
        <main id="main" tabindex="-1">
          {o.flash ? <div class="toast" role="status" data-toast>{<Icon name="circle-check" />}<span>{o.flash}</span></div> : null}
          <DocumentationLinks section={o.section ?? ""} path={ctx.path} method={ctx.method} signedIn={signedIn} />
          {body}
        </main>
        <Footer id={id} at={ctx.started} />
      </div>
      {status?.you ? <AskAIPanel principal={status.you} /> : null}
    </body>
  </html>;
  return "<!doctype html>" + render(doc);
}

export { Html };
