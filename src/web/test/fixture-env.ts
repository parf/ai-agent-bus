/** Keep the caller's bus identity and daemon settings out of disposable fixtures. */
export function fixtureEnv() {
  return Object.fromEntries(Object.entries(process.env).filter(([name]) => !name.startsWith("AGENT_BUS_")));
}
