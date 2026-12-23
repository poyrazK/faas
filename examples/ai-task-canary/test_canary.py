import io
import json
import unittest
from uuid import uuid4

from canary import TaskCanary


class TicketTest(unittest.TestCase):
    def test_retry(self):
        calls = []

        def send(request, **kwargs):
            calls.append((request.full_url, request.method, request.data))
            self.assertFalse(request.has_header("Authorization"))
            response = io.BytesIO(b"{}")
            response.status = 204 if request.full_url.endswith("outcome") else 200
            return response

        study, task, event = [str(uuid4()) for _ in range(3)]
        ticket = TaskCanary(study, task, url="http://relay", send=send)
        ticket.enroll()
        ticket.enroll()
        ticket.call({"question": "example"})
        ticket.outcome(event, None)
        ticket.outcome(event, None)
        ticket.receipt()
        self.assertEqual(calls[5][1], "GET")
        self.assertEqual(calls[0], calls[1])
        self.assertEqual(calls[2][0], f"http://relay/ai-rollouts/{study}/tasks/{task}/call")
        self.assertEqual(calls[3], calls[4])
        self.assertEqual(json.loads(calls[3][2]), {"event_id": event, "status": "failed"})
