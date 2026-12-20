"""Synthetic smoke test only. Two separate model calls can be billed."""
import os
import sys
from uuid import uuid4

from canary import TaskCanary


def main():
    if os.getenv("GREGALE_AI_TASK_CANARIES") != "true" or sys.argv[1:] != ["--approve-two-calls"]:
        raise SystemExit("Requires explicit approval in a private test app")
    ticket = TaskCanary(os.environ["GREGALE_ROLLOUT_ID"], str(uuid4()))
    first = ticket.enroll()
    retry = ticket.enroll()
    if any(first[k] != retry[k] for k in ("trace_id", "route_id")):
        raise RuntimeError("Assignment mismatch")
    ticket.call({"question": "How can I update my delivery address?"})
    ticket.call({"question": "Retry the address question with a shorter reply."})
    # Real apps wait for a business outcome and reuse a persisted event ID.
    event = str(uuid4())
    ticket.outcome(event, True)
    ticket.outcome(event, True)
    print(ticket.receipt())


if __name__ == "__main__":
    main()
