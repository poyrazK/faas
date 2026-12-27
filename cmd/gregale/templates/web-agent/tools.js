// The agent's tools. Each has a JSON Schema for its input and a run function;
// what run returns goes back to the model. A thrown error becomes a failed
// tool result, and its message is shown to the model but not to the visitor.
//
// The model reads what visitors type, so treat every input as untrusted. Keep
// these tools read-only: a tool that changes something belongs in the page,
// where the visitor approves it (README.md, "Let the agent act").
//
// run gets (input, { user, signal }). user is null for an anonymous visitor,
// or { id, name, claims } from your site's token. A tool with signedIn: true
// is offered to signed-in visitors only. Look records up by user.id, never by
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
export const tools = [
  {
    name: "current_time",
    description: "Get the current date and time in UTC. Call this when the answer depends on today's date or the time.",
    input_schema: { type: "object", properties: {}, additionalProperties: false },
    run: async () => new Date().toISOString(),
  },
];
