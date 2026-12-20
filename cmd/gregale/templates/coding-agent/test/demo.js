import { simulate } from './fixture.js'

const run = await simulate({ lostSubmit: true, askForCheck: true })
if (run.status !== 'succeeded') throw new Error(run.error)
console.log('Offline review · simulated GitHub, sandbox and model')
for (const step of run.journal) {
  console.log('  ' + step.name + '  ' + step.status +
    (step.attempt > 1 ? ' (' + step.attempt + ' attempts, same job key)' : ''))
}
if (run.output.budget) {
  const { used, limits, stopReason } = run.output.budget
  console.log('Agent used ' + used.turns + '/' + limits.maxTurns + ' turns, ' +
    used.sandboxJobs + '/' + limits.maxSandboxJobs + ' optional jobs, ' + used.tokens + ' tokens · ' + stopReason)
}
console.log('\n' + run.output.body)
console.log('\nDraft only. No GitHub review was posted.')
