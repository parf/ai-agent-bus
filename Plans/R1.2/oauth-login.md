# Sign in with an outside provider

📌 **TL;DR:** An administrator adds an outside OAuth2 provider (Google, GitHub, a company sign-in) under an ID of their choosing. A person then signs in through that provider and receives their own bus token, with no SSH, local account or published key needed. Owner idea, 2026-12-17, for R1.2.

## The idea

Owner, 2026-12-17: "add support for external OAuth2 providers; once added by admin with some ID - user can login and receive its token".

- **An administrator adds a provider** under an ID, with the client credentials that provider issued for this bus. The client secret is a secret, kept like any other, never in Configuration.
- **A person signs in** through the provider in a browser, from the web face or from a link the CLI prints, and the answer is that person's bus token: a fourth way next to the ones in [getting a token](../../docs/02-access.md#getting-a-token).
- **The bus is the OAuth2 client here.** The reverse, outside clients signing in to the bus, is [admin MCP over OAuth](../R2.0-Future/FUTURE.md#admin-mcp-over-oauth), a separate item that could later reuse the same sign-in.

## Who gets in

Owner, 2026-12-25 ([Q475](resolved.md#Q475)). Without a rule, anyone with a Google account could sign in.

- **By an administrator's rule:** the first sign-in creates the User when the account matches a rule set for that provider, such as a company mail domain or membership in a GitHub organization.
- **By hand:** everybody else signs in only to a User an administrator created and mapped to the account.
- **No match:** no User and no token.
- **Proposed detail:** a mail address counts only when the provider says it is verified.
- For LDAP, whoever is in the connected directory appears by themselves; that source is in the [sign-in layer](../R2.0-Future/sign-in-layer.md#the-common-layer).

## Rules worth keeping

- **No token for an unknown identity:** the current rule that no path issues a token before the identity is established holds; the provider proves who signed in, and the bus decides which User that is, by [who gets in](#who-gets-in).
- **Each provider is its own trust:** removing or disabling a provider stops new sign-ins through it; tokens already issued follow the ordinary [token lifetime](../../docs/02-access.md#token-lifetime).
- **The callback needs a reachable address:** the provider returns the browser to the bus, so the web face must be reachable at the address registered with the provider.

## Not yet decided

Linking several accounts to one person waits on [identity linkage](../R1.3/QUESTIONS.md#identity-linkage).
