# Recover confirmed handler failures after a checked rollback

Date 2026-12-01. Status accepted.

Record handler recovery approvals against the exact release event window after
a checked rollback. Use retained event roots and the terminal attempt ledger to
identify original application deliveries whose final result came from the
rolled-back deployment. Approval rechecks eligibility. The durable execution
recovery worker reuses the invocation replay ledger, budget, and result capture.

Attach the exact restored window and replay generation to each admitted
invocation in the same transaction. The scheduler and internal gateway resolve
that guard inside the invocation dispatch snapshot and pin the delivery to the
restored deployment while its window still serves production. Keep the guard
until the invocation is removed. Release history and job retention may expire
independently of the dispatch guard.

Ship the schema, scheduler, and internal gateway dispatch guards before making
the approval endpoint available on a rolling deployment. An operator reviews
any external effects of the original attempts before approving a page.
