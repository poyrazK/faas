import test from "node:test"
import assert from "node:assert/strict"
import { randomUUID } from "node:crypto"
import { taskCanary } from "./canary.mjs"

test("a retry and repeated outcome keep the task identity", async () => {
  const study = randomUUID(), task = randomUUID(), event = randomUUID()
  const calls = []
  const ticket = taskCanary(study, task, {url:"http://relay", send: async (url, opts) => {
    calls.push([url, opts])
    return url.endsWith("outcome") ? new Response(null, {status:204}) : Response.json({task_id:task})
  }})
  await ticket.enroll()
  await ticket.enroll()
  await ticket.call({question:"example"})
  await ticket.outcome(event, true)
  await ticket.outcome(event, true)
  await ticket.receipt()
  assert.equal(calls[5][1].method, "GET")
  assert.equal(calls[0][0], "http://relay/ai-rollouts/"+study+"/tasks/"+task)
  assert.deepEqual(calls[0],calls[1])
  assert.deepEqual(calls[3],calls[4])
  assert.equal(calls[2][1].method,"POST")
  assert.deepEqual(JSON.parse(calls[3][1].body), {event_id:event,status:"completed",quality_passed:true})
  assert.equal(calls[0][1].headers.Authorization, undefined)
})
