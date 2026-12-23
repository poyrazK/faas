// The agent's tools. Each has a JSON Schema for its input and a run function;
// what run returns goes back to the model. A thrown error becomes a failed
// tool result, and its message is shown to the model but not to the visitor.
//
// Visitors are anonymous and the model reads what they type, so treat every
// input as untrusted. Keep these tools read-only, and never let one reveal a
// record that only its owner should see.
export const tools = [
  {
    name: "current_time",
    description: "Get the current date and time in UTC. Call this when the answer depends on today's date or the time.",
    input_schema: { type: "object", properties: {}, additionalProperties: false },
    run: async () => new Date().toISOString(),
  },
];
