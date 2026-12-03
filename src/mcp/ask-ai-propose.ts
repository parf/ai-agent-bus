// Both the Claude channel and the native adapters submit through the same
// bridge. The runner validates and stores the draft for Web Face review.
export const proposalActions = ["agent-description", "group-members", "user-status"];

export const proposalTool = {
  name: "propose",
  description: "Submit one change for the owner to review in the Ask AI panel. This never applies the change. Use canonical names. For agent-description, value is the new description. For group-members, value is the complete replacement list of member names. For user-status, value is active or inactive.",
  inputSchema: {
    type: "object" as const,
    properties: {
      action: { type: "string", enum: proposalActions },
      target: { type: "string" },
      value: { oneOf: [{ type: "string" }, { type: "array", items: { type: "string" } }] },
    },
    required: ["action", "target", "value"],
    additionalProperties: false,
  },
};

export function toolError(text: string) {
  return { isError: true, content: [{ type: "text" as const, text }] };
}

export class ProposalForwarder {
  #pending?: { id: string; finish: (message?: string) => void };

  constructor(private readonly send: (packet: object) => Promise<void>) {}

  accept(id: unknown, text: unknown) {
    if (this.#pending && this.#pending.id === id && (text === undefined || typeof text === "string")) {
      this.#pending.finish(text);
    }
  }

  async propose(args: Record<string, unknown>) {
    if (this.#pending) return toolError("Wait for the previous proposal to reach the panel.");
    const { action, target, value } = args;
    if (typeof action !== "string" || !proposalActions.includes(action)) {
      return toolError("Ask AI does not support that proposed action. Use the corresponding Web Face page.");
    }
    if (typeof target !== "string" || !target || value === undefined ||
        Object.keys(args).some(key => key !== "action" && key !== "target" && key !== "value")) {
      return toolError("An Ask AI proposal needs an action, a canonical target and its new value.");
    }
    const proposal = { action, target, value };
    if (Buffer.byteLength(JSON.stringify(proposal)) > 12 * 1024) return toolError("The Ask AI proposal is too large.");

    const id = crypto.randomUUID();
    let timer: ReturnType<typeof setTimeout> | undefined;
    const outcome = new Promise<string | undefined>(finish => {
      this.#pending = { id, finish };
      timer = setTimeout(() => finish("The runner did not confirm receipt of the proposal. Check the Ask AI panel."), 6000);
    });
    try {
      await this.send({ kind: "propose", id, proposal });
      const error = await outcome;
      if (error) return toolError(error);
      return { content: [{ type: "text" as const, text: "Proposal submitted for review. Open the Ask AI panel to confirm it." }] };
    } catch {
      return toolError("The proposal could not be delivered to the Ask AI runner.");
    } finally {
      clearTimeout(timer);
      this.#pending = undefined;
    }
  }
}
