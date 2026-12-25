# Sign in with an outside provider

📌 **TL;DR:** An administrator adds an outside OAuth2 provider (Google, GitHub, a company sign-in) under an ID of their choosing. A person then signs in through that provider and receives their own bus token, with no SSH, local account or published key needed.
Part of [one sign-in](README.md#one-sign-in-for-everything); owner idea, 2026-12-17, planned for R1.2, not built.

## The idea

Owner, 2026-12-17: "add support for external OAuth2 providers; once added by admin with some ID - user can login and receive its token".

- **An administrator adds a provider** under an ID, with the client credentials that provider issued for this bus. The client secret is a secret, kept like any other, never in Configuration.
- **A person signs in** through the provider in a browser, from the web face or from a link the CLI prints, and the answer is that person's bus token: a fourth way next to the ones in [getting a token](../../../docs/02-access.md#getting-a-token).
- **The bus is the OAuth2 client here.** The reverse, programs letting people in through the bus, is [its own plan](through-the-bus.md#sign-in-through-the-bus). AI clients that manage the bus over MCP are [admin MCP over OAuth](../../R2.0-Future/FUTURE.md#admin-mcp-over-oauth), a separate item that could later reuse that sign-in.

## One layer for every provider

Owner, 2026-12-25: a single authorization layer is "the right, good idea, we must not lose it". Every way in ends with the same answer: which provider, that provider's permanent ID for the person, and their name and mail. The bus then decides what they may do.

| Source | How it fits |
|---|---|
| Google, a company sign-in, Clerk | Plain OIDC: the same code, different settings ([Clerk as a provider](https://clerk.com/docs/guides/configure/auth-strategies/oauth/single-sign-on)) |
| GitHub | OAuth2 only: GitHub [does not issue ID tokens for users](https://docs.github.com/en/apps/github-authentication-discovery-endpoints), so a small adapter asks its API who signed in |
| LDAP and AD | Not OAuth2: [its own adapter](ldap.md#people-and-groups-from-ldap) |

## Who gets in

Owner, 2026-12-25 ([Q475](../resolved.md#Q475)). Without a rule, anyone with a Google account could sign in.

- **By an administrator's rule:** the first sign-in creates the User when the account matches a rule set for that provider, such as a company mail domain or membership in a GitHub organization.
- **By hand:** everybody else signs in only to a User an administrator created and mapped to the account.
- **No match:** no User and no token.
- **Proposed detail:** a mail address counts only when the provider says it is verified.
- For LDAP, whoever is in the connected directory appears by themselves; see [people from LDAP](ldap.md#people).

## Rules worth keeping

- **No token for an unknown identity:** the current rule that no path issues a token before the identity is established holds; the provider proves who signed in, and the bus decides which User that is, by [who gets in](#who-gets-in).
- **Each provider is its own trust:** removing or disabling a provider stops new sign-ins through it; people already in stay in, by the ordinary [token lifetime](../../../docs/02-access.md#token-lifetime).
- **The callback needs a reachable address:** the provider returns the browser to the bus, so the web face must be reachable at the address registered with the provider.

## Not yet decided

Linking several accounts to one person waits on [identity linkage](../../R1.3/QUESTIONS.md#identity-linkage).
