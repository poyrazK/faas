# Attribute delivery impact to a routing drift incident

Record the start of the last healthy routing check when an incident opens.
The report follows that boundary through restoration or the end of the
publisher's serving window. For an open incident, each read uses its current
observation time. Older incidents with no healthy checkpoint start at
detection and report partial coverage.

In a read-only database snapshot, inspect production receipts stamped with
the publisher's app identity. Evaluate the sealed subscriber declarations
that the rehearsal actually exercised. An expected recipient is missed when
the acceptance snapshot or terminal original routing outcomes show that it
could not receive the event. Extra delivery requires a successful original
handler completion bound to the incident's recorded unexpected subscription
and that exact receipt. Use an unverified finding when evidence is missing
or a relevant delivery is still in flight. Receipt IDs and links identify
findings. Counts can overlap for a single receipt.

Use the receipt retention policy and a bounded scan of the account's
acceptance index and matching delivery evidence. Return the scanned interval
and any coverage limits. All findings in the scanned interval have receipt
links and can be refreshed as original deliveries finish. Use the deployment
owner, named app authorization and the event receipt MFA and read policy for
access to the report.
