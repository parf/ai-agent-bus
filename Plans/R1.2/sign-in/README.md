# One sign-in for everything

📌 **TL;DR:** People sign in once, through agent-bus (AB), and every program of ours knows who they are and which groups they are in. mdhouse, memex and TaskTrail stop keeping their own users.
People may come from Google, GitHub, Clerk or the company directory (LDAP). When someone leaves, one switch closes their way in, and everything they set up keeps working.
This page is the whole idea in short; the details are in [separate plans](#the-plans). Planned for R1.2, not built.

## Why

Many programs already work on AB, and each one repeats its own users and groups. They are clients of AB anyway, so one system is enough.

| Today | With one sign-in |
|---|---|
| A new person is added in every program separately | They are added once, or appear by themselves from the company directory |
| A person who leaves must be found and removed everywhere | One switch, one place |
| "Developers" is a different list in each program | One group, the same everywhere |
| Every new program writes its own sign-in and user pages | It connects to AB and starts with people and groups on the first day |

## How it works

```mermaid
flowchart LR
  G[Google, GitHub, Clerk] --> AB
  L[Company directory, LDAP] --> AB
  T[AB token] --> AB
  AB[agent-bus: people, groups, sign-in] --> M[mdhouse]
  AB --> X[memex]
  AB --> K[TaskTrail]
  AB --> O[Other programs]
```

- **On the left,** where people come from and how they prove who they are. They use an account they already have; AB has no passwords and never will.
- **In the middle,** AB decides who may enter which program.
- **On the right,** each program learns who came in and which of their groups matter to it. It keeps only its own rights, such as who may write in which project.
- **The link is a common standard,** OpenID Connect (OIDC), so ready-made programs that support it can connect too, not only ours.

## What we get

- **One list of people and groups** for all programs.
- **People and AI agents in the same groups.** An AB group already holds both, so one group can give a team and its agents the same access.
- **A new program without user management.** TaskTrail need not write it at all.
- **A safe way to say goodbye.** The person cannot come in; their agents, services and groups go on.
- **No interruptions.** Nobody is ever forced to sign in again.
- **Freedom to change providers.** Programs know only AB, so replacing Google with Clerk changes nothing in them.

## Use cases

| Situation | What happens |
|---|---|
| **A new developer joins** | They are added to `developers` in the company directory and appear in AB by themselves. After one sign-in, mdhouse, memex and TaskTrail open with the rights that group has |
| **Someone leaves** | The daily check sees it and closes their sign-in. Their nightly report and agents keep running until a colleague takes them over |
| **A contractor for a month** | The head of development adds them to `@developers` in AB, with no request to the directory's administrators, and removes them later |
| **A small team without a directory** | The administrator allows the company's mail domain; everyone signs in with Google |
| **A ready-made program** | An administrator connects Grafana to AB and allows one group. Nobody creates accounts in Grafana |
| **A program of our own** | TaskTrail asks AB who came in, and writes only the rules about tasks |

## What stays outside

- **Rights inside a program.** AB says who the person is and whether they may enter; the program decides what they may do there.
- **Passwords.** AB neither keeps nor asks for them.
- **One person alone on their own computer.** Proposed: mdhouse keeps working there without AB and without any sign-in, as now.

## What it costs us

| Risk | Answer |
|---|---|
| AB becomes the door to everything: if it is down, nobody new gets in | People already inside keep working; [a program never throws them out](through-the-bus.md#when-the-bus-does-not-answer) because AB is silent |
| One stolen account opens several programs | Closing one sign-in shuts all of them; each program still opens only to its own groups |
| The programs have live users and rights | Each one [moves on its own](programs.md#moving-without-losing-access), and the old way goes only after the new one is proven |

## The plans

Everything may go [in parallel](#order-of-work). The first plan is the main one.

| Plan | What it covers |
|---|---|
| [Sign-in through the bus](through-the-bus.md#sign-in-through-the-bus) | **The main part:** how a program lets people in through AB |
| [Sign in with an outside provider](outside.md#sign-in-with-an-outside-provider) | Google, a company sign-in, Clerk, GitHub, and who may get in |
| [People and groups from LDAP](ldap.md#people-and-groups-from-ldap) | The company directory and its groups on AB |
| [When a person leaves](leaving.md#when-a-person-leaves) | The daily check, closed sign-in, handing over |
| [Moving our programs](programs.md#moving-our-programs-to-the-bus) | mdhouse, memex and TaskTrail: what goes, what stays |

## Order of work

Owner, 2026-12-25: everything may go in parallel, by different teams, in any order; the main thing is signing in through AB by OIDC.

1. **This page is accepted** by the owner.
2. **AB's team describes** the sign-in for programs ([SI.1](../TODO.md#sign-in-layer)), and the three program teams confirm it suits them. Nobody has to wait for finished code.
3. **Everyone builds at the same time:** AB's team the sign-in, the providers and LDAP; each program's team its own move.

## How we know it is done

- mdhouse, memex and TaskTrail keep no list of people or groups of their own when used by a team.
- A new person gets into all three after one action by an administrator, or none when they come from the directory.
- Closing one sign-in shuts the person out of all three, and their agents and services go on.

## Waiting for the owner

- [May mdhouse work without AB](programs.md#not-yet-decided) for one person? Proposed: yes.
- [How does a person known only from LDAP sign in](ldap.md#not-yet-decided), since AB takes no passwords? Proposed: with a token, a key or the company's sign-in page.
- [What happens to scripts on a personal token](leaving.md#not-yet-decided) when its owner's sign-in is closed? Proposed: the token is refused, and the administrator is warned first.
