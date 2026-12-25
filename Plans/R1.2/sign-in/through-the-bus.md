# Sign-in through the bus

📌 **TL;DR:** A program sends the person to the bus, the bus answers who they are, and the program lets them in. The program stores no passwords and never sees the person's bus token.
An administrator adds each program once and decides who may enter it and which groups it is told about. The main part of [one sign-in](README.md#one-sign-in-for-everything); planned for R1.2, not built.

## What a person sees

1. They open mdhouse and press **Sign in**.
2. The browser goes to the bus. If they are already signed in there, nothing is asked.
3. Otherwise they prove who they are, [in one of the ways below](#how-a-person-proves-who-they-are).
4. The browser returns to mdhouse, and they are in.

## What an administrator does

- **Adds the program** as a [service](../../../docs/03-records-service.md#what-a-service-is), the kind of record the bus already has.
- **Says who may enter** with the service's ordinary [access list](../../../docs/02-access.md#acl): the same people and groups as everywhere on the bus. There is no second system of rights.
- **Marks the groups** the program is told about.

## What the program learns

| It learns | It does not learn |
|---|---|
| A permanent ID of the person, which stays when their name or mail changes | Their bus token |
| Name and mail | Which outside account they used |
| Those of their groups that an administrator marked for this program (owner, 2026-12-25) | Any other group they are in |

The program's own rights are then given to these people and groups.

## How a person proves who they are

Approved by the owner, 2026-12-25.

| Way | When |
|---|---|
| **The bus token they already hold** | First: the [Web Face](../../../docs/05-discovery.md#signing-in) already signs people in with it. They get it with `agent-bus token`, over SSH with a key an administrator added, or from an administrator |
| **An outside provider** | With [outside sign-in](outside.md#sign-in-with-an-outside-provider) |
| **Passkey** | Later, for people who have neither at hand |
| Password | Never |

## Staying signed in

Owner, 2026-12-25: nobody is ever forced to sign in again; "for us this is critical". So the program does not wait for a session to run out. Proposed: from time to time it asks the bus, without the person, whether they may still enter and which marked groups they are in now.

| The bus answers | The program |
|---|---|
| Yes | goes on, with the current groups |
| No: the sign-in is [closed](leaving.md#closed-sign-in), or the person lost access to this program | ends the session |
| Nothing | goes on, [as below](#when-the-bus-does-not-answer) |

The bus's own web page does not work this way yet: its session [ends after a time without use and at a bus restart](../../../docs/05-discovery.md#signing-in). A program's session must not depend on that one.

## When the bus does not answer

Proposed: people already inside keep working with the groups known last; new people wait until the bus is back. Silence never means "no".

## Which programs can connect

- **Ours,** through the same standard as everybody else, not a private shortcut.
- **Ready-made ones** that support OIDC. Grafana, for example, [accepts any such provider and can take roles from its groups](https://grafana.com/docs/grafana/latest/setup-grafana/configure-access/configure-authentication/generic-oauth/).
- **Ones that know only LDAP:** the bus would have to act as an LDAP server. Worth building only for a named program that can use nothing else.

## Not yet decided

- How often a program asks again. It sets how long a person whose sign-in was closed can stay inside.
- At which address people reach the bus's sign-in page when a company runs several nodes.
