# Assert output events before production promotion

A fixture may declare one expected output source and type plus an object the output data must contain. The contained gateway accepts the fixture invocation ID from the guest's publish request. Capture checks the sandbox app, account, run, active invocation and deadline before storing that association. Event identity and deduplication follow the normal rehearsal publish contract.

Count accepted events across the fixture's attempts. The check fails when it sees zero or several accepted events, mismatched data, or incomplete evidence for the declared output. An unattributed event of the requested source and type makes that evidence incomplete. Outputs from another fixture cannot satisfy the assertion.

The worker uses the capture run lock to read the results and seal capture in the same transaction as the verdict. PostgreSQL requires sealed evidence before an opted-in check can pass, including during rolling upgrades.
