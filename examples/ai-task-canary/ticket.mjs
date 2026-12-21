import { randomUUID } from "node:crypto"
import { taskCanary } from "./canary.mjs"

// Explicit synthetic smoke test only. Two separate model calls can be billed.
if (process.env.GREGALE_AI_TASK_CANARIES !== "true" || process.argv[2] !== "--approve-two-calls")
  throw new Error("Requires explicit approval in a private test app")
const ticket = taskCanary(process.env.GREGALE_ROLLOUT_ID, randomUUID())
const first = await ticket.enroll()
const retry = await ticket.enroll()
if (retry.trace_id !== first.trace_id || retry.route_id !== first.route_id) throw new Error("Assignment mismatch")
await ticket.call({question:"How can I update my delivery address?"})
await ticket.call({question:"Retry the address question with a shorter reply."})
// A real app waits for the business outcome and reuses a persisted event ID.
const event = randomUUID()
await ticket.outcome(event, true)
await ticket.outcome(event, true)
console.log(await ticket.receipt())
