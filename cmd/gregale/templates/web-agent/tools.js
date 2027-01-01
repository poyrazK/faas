// The agent's tools. Each has a JSON Schema for its input and a run function;
// what run returns goes back to the model. A thrown error becomes a failed
// tool result, and its message is shown to the model but not to the visitor.
//
// The model reads what visitors type, so treat every input as untrusted.
//
// A tool that changes something needs approve: true. It then runs only after
// the visitor has seen its title and its input and pressed Allow. Use it with
// signedIn: true for anything that belongs to someone, and check in run that
// it is theirs. It gets a key that stays the same if the call arrives twice:
// pass it on as an idempotency key, or an order may be refunded twice. A tool
// without approve must only read.
//
// run gets (input, { user, signal, key, conversation }). user is null for an
// anonymous visitor, or { id, name, claims } from your site's token. A tool
// with signedIn: true is offered to signed-in visitors only. Look records up by user.id, never by
// an ID from the input: the visitor could ask for someone else's.
//
// A tool with public: true is also offered to other AI apps, if the agent has an
// MCP address (README.md). They call it directly, so check the input: no model
// of yours has seen it. They learn only that a call failed, not the message of
// a thrown error: return text for what they should read.
//
//   {
//     name: "my_orders",
//     description: "List the visitor's own recent orders and their status.",
//     input_schema: { type: "object", properties: {}, additionalProperties: false },
//     signedIn: true,
//     run: async (input, { user }) => ordersOf(user.id),
//   }
//   {
//     name: "cancel_order",
//     title: "Cancel this order?",
//     description: "Cancel one of the visitor's orders that has not shipped.",
//     input_schema: { type: "object", properties: { order: { type: "string" } }, required: ["order"], additionalProperties: false },
//     signedIn: true,
//     approve: true,
//     run: async ({ order }, { user, key }) => cancelOrder(order, { owner: user.id, idempotencyKey: key }),
//   }
export const tools = [
  {
    name: "current_time",
    description: "Get the current date and time in UTC. Call this when the answer depends on today's date or the time.",
    input_schema: { type: "object", properties: {}, additionalProperties: false },
    run: async () => new Date().toISOString(),
  },
];
