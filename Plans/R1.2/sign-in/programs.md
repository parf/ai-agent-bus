# Moving our programs to the bus

📌 **TL;DR:** mdhouse, memex and TaskTrail give up their own people, groups and sign-in and use the bus's. Each keeps its own rights: who may write in a project, read a collection or close a task.
The teams move independently, each when it is ready. Part of [one sign-in](README.md#one-sign-in-for-everything); planned for R1.2, not built.

## Why

Owner, 2026-12-25: many programs already work on the bus and each repeats its own system of users and groups; since they are its clients anyway, that system goes and the bus's stays as the only one.

## Who keeps what

| The bus | The program |
|---|---|
| Who the person is, their name and mail | A link to the person by their permanent ID |
| Groups and their members | Rights given to those people and groups |
| Sign-in, closing it, who may enter the program | What a person may do once inside |

## The three programs

As read in their public repositories on 2026-12-25.

| | Today | Goes | Stays |
|---|---|---|---|
| [**mdhouse**](https://github.com/parf/mdhouse/blob/main/doc/access.md) | Local passwords, or GitHub sign-in for a team; its own groups; rights per project | For a team: its users, groups, bans and GitHub sign-in | Rights per project, public projects, the read-only viewer |
| [**memex**](https://github.com/parf/memex/blob/main/Plans/mvp/Access.md) | One user, its own tokens for clients, groups for agents; it plans to take users and groups from mdhouse | That plan, and its own groups of people | Who sees which item, and what each client or agent may do |
| [**TaskTrail**](https://github.com/parf/tasktrail) | No users yet, at the brainstorm stage | Nothing to remove | Its own rules about tasks |

- **mdhouse gives the bus a head start:** its GitHub sign-in works and is a pattern for [outside sign-in](outside.md#sign-in-with-an-outside-provider).
- **memex must first tell people apart.** Today any person who writes to it over the bus is [treated as its administrator](https://github.com/parf/memex/blob/main/src/access/access.ts). That is right for one user and unsafe for a team, so it changes before a second person is let in.
- **TaskTrail is the cheapest to start with:** it can be written for the bus's people from the first day.

## Moving without losing access

Proposed, for a program that already has users:

1. Match each user to a person on the bus. For mdhouse the GitHub login can help; an administrator confirms every match.
2. Copy the groups to the bus, and leave the rights in the program, now given to the bus's groups.
3. Show an administrator who would gain or lose access before anything changes.
4. Switch the sign-in. The old one goes only after the new one is proven.

## Not yet decided

- **Work without the bus.** memex already requires it, and TaskTrail is built around it; the question is only mdhouse, whose personal use [needs no account](https://github.com/parf/mdhouse/blob/main/Plans/R3/README.md). Proposed: one person on their own computer needs neither the bus nor a sign-in; a team needs the bus.
- **A team that uses mdhouse without the bus today,** by passwords or GitHub: whether that way stays for them. Proposed: no, a team connects to the bus.
