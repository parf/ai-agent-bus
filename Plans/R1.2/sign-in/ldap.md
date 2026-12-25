# People and groups from LDAP

📌 **TL;DR:** The bus reads the company directory (LDAP or Active Directory). Its people appear on the bus by themselves, and the groups an administrator chooses appear as bus groups with the same members.
On the bus such a group can carry its own additions, such as a manager or a contractor. Part of [one sign-in](README.md#one-sign-in-for-everything); planned for R1.2, not built.

## People

- **They appear by themselves:** whoever is active in the connected directory becomes a person on the bus (owner, 2026-12-25).
- **They leave by themselves:** the [daily check](leaving.md#the-daily-check) closes the sign-in of whoever is gone from it.
- **The bus only reads the directory** and never changes it.

## Groups

Owner, 2026-12-25: an LDAP group creates its mirror on the bus by itself. It is the same group in both places, and on the bus it can carry additional, bus-only access settings.

| Part of the group | Where it comes from |
|---|---|
| Name and the people from LDAP | LDAP, copied by itself; not edited on the bus |
| [Maintainers](../../../docs/01-identity-and-authority.md#record-authority), extra members, the places the group gives access to | The bus; an update from LDAP never touches them |
| Owner | The daemon Owner |

Example: LDAP has `developers`, so `@developers` appears on the bus with the same people. An administrator makes the head of development its Maintainer. They can then manage the bus part without rights in LDAP, for example add a contractor who is not there.

Proposed details:

- **Only chosen groups:** an administrator says which LDAP groups are mirrored, since a company directory may hold hundreds.
- **A taken name:** a mirror never takes over a bus group that already has its name; the administrator is told.
- **A group deleted in LDAP:** its mirror loses the LDAP people and keeps the bus part.

## Not yet decided

- **How a person known only from LDAP signs in.** The directory proves people by password, and the bus [never takes one](through-the-bus.md#how-a-person-proves-who-they-are). Proposed: LDAP says who exists and in which groups, and the person proves themselves with a bus token, a key or the company's own sign-in page.
- **One person from two sources.** For somebody from LDAP to come in through Google, the bus must know that both are the same person. Joining accounts is [planned for R1.3](../../R1.3/QUESTIONS.md#identity-linkage); at least this case is needed here. Proposed: join them by a company mail address the provider has verified.

## One source, not two

AD is an LDAP v3 server, so **one protocol and one code path** cover both;
write it `LDAP/AD`.

Query it by **shelling out to `ldapsearch`** (openldap-clients), as with every
other external tool ([modules § external tools](../../../src/MODULES.md#external-tools)):
no LDAP library to depend on, and TLS, GSSAPI/Kerberos and the whole bind story are the system's
problem, configured once by whoever runs the directory. A source is then a
saved `ldapsearch` invocation plus the attribute map.

The daily check compares the stored permanent ID, so a renamed person stays the same person.

## Only the attribute names differ

| | OpenLDAP | Active Directory |
|---|---|---|
| Login | `uid` | `sAMAccountName`, or `userPrincipalName` (`parf@corp.example`) |
| **Stable id** (what a re-check compares) | `entryUUID` | **`objectGUID`** — AD has no `entryUUID`; binary, escape it in filters |
| Person name | `displayName` | `displayName` |
| Mail | `mail` | `mail` |
| Photo | `jpegPhoto` | `thumbnailPhoto` |
| Public key | `sshPublicKey` (OpenSSH-LPK schema) | **none by default** — schema extension, or the key comes from normal registration |

## AD specifics before writing the invocation

- **Ports**: 389 / 636, plus 3268 / 3269 for the Global Catalog.
- **Bind**: GSSAPI/Kerberos preferred (`ldapsearch -Y GSSAPI`); simple bind
  over cleartext is usually refused by policy — expect LDAPS or StartTLS.
- **Paging**: results are capped at 1000; the paged-results control is required
  for anything larger.
- **Nested groups** need the matching rule `1.2.840.113556.1.4.1941`.
- **No SSH keys** is a non-issue: AD supplies the name and the stable id, the
  public key comes from the normal registration path (or from a schema
  extension where the org already made one, e.g. what
  `sss_ssh_authorizedkeys` reads).
