import { expect, test } from "bun:test";
import { membersAndReaders } from "../pages/people.tsx";

test("a group's (secrets) entries are readers, never members or counted as such", () => {
  const { members, readers } = membersAndReaders(["alice@h", "@inner", "bob@h(secrets)", "@devs(secrets)", "carol@h(ops)"]);
  expect(members).toEqual(["alice@h", "@inner", "carol@h(ops)"]);
  expect(readers).toEqual(["bob@h(secrets)", "@devs(secrets)"]);
});
