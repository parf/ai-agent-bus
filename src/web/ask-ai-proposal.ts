// Fixed Web Face operations. A proposal can supply values for one of these
// changes, never a request path, authority, or a browser-authored mutation.
export type AskAIProposal = { id: string; title: string; target: string; effect?: string };

type Change = {
  preview: AskAIProposal;
  path: "/manage" | "/user/state";
  body: Record<string, unknown>;
};

export const proposalID = /^[A-Z2-7]{26,64}$/;
export const proposalUnavailable = "This Ask AI proposal is no longer available.";
export const unsupportedProposal = "Ask AI does not support that proposed change. Use the corresponding Web Face page.";

export function proposedChange(input: unknown): Change | undefined {
  if (!input || typeof input !== "object") return;
  const { id, action, target, value } = input as Record<string, unknown>;
  if (typeof id !== "string" || !proposalID.test(id) || typeof target !== "string" ||
      target.length > 64 || target.trim() !== target || !/^[#@]?[a-z0-9][a-z0-9+@/._-]*$/.test(target)) return;
  const preview = { id, target };
  switch (action) {
    case "agent-description":
      if (!target.startsWith("#") || typeof value !== "string" || new TextEncoder().encode(value).length > 2000) return;
      return {
        preview: { ...preview, title: value ? "Set agent description" : "Clear agent description", effect: value },
        path: "/manage", body: { name: target, descr: value },
      };
    case "group-members":
      if (!target.startsWith("@") || !Array.isArray(value) || value.length > 100 ||
          value.some(member => typeof member !== "string" || member.trim() !== member || !/^[#@]?[a-z0-9][a-z0-9+@/._-]{0,63}$/.test(member))) return;
      return {
        preview: { ...preview, title: "Replace all group members", effect: value.length ? value.join("\n") : "No members" },
        path: "/manage", body: { name: target, allow: value },
      };
    case "user-status":
      if (!/^[a-z0-9][a-z0-9+@._-]*$/.test(target) || (value !== "active" && value !== "inactive")) return;
      return {
        preview: { ...preview, title: value === "active" ? "Activate user" : "Deactivate user" },
        path: "/user/state", body: { name: target, status: value },
      };
  }
}
