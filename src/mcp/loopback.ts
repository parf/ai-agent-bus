/** The settings that keep calls to this machine's own loopback addresses direct when the environment names a proxy;
 *  empty when it names none. Every other address goes as the person set it: what either spelling of NO_PROXY says
 *  stays, and is only added to. Self-contained, because agy's bind script carries a copy (launchers/agy-plugin.ts). */
export function loopbackNoProxy(env: Record<string, string | undefined>): Record<string, string> {
  if (!["HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"].some(k => env[k] || env[k.toLowerCase()])) return {};
  const add = (value = "") => {
    const list = value.split(",").map(s => s.trim()).filter(Boolean);
    return list.includes("*") ? value : [...new Set([...list, "127.0.0.1", "localhost", "::1", "127.0.0.0/8"])].join(",");
  };
  return { NO_PROXY: add(env.NO_PROXY || env.no_proxy), no_proxy: add(env.no_proxy || env.NO_PROXY) };
}

/** Called once, before a program's first request: it covers every request the program makes from then on, and the
 *  programs it starts. */
export function loopbackDirect(): void {
  Object.assign(process.env, loopbackNoProxy(process.env));
}
