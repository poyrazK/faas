# Page routing incident recovery across the retained window

Scan the account's existing acceptance index in bounded pages. A
continuation names the incident, fixed incident window, retention floor, and
last visited acceptance timestamp and receipt ID. Resume strictly before
that pair so equal acceptance timestamps and pages without eligible receipts
still make progress. Reevaluate the retained range and delivery evidence
with each request. Carry the earlier retention floor across requests when a
plan change extends retention.

Report the scanned interval and the number of publisher receipts examined and
unverified on each page. Report retention and checkpoint gaps separately from
the presence of another page. Use the existing original-delivery proof for
unverified outcomes. Treat evidence beyond the proof budget as unverified.

Each approval selection contains only the exact eligible receipts shown in
its group. Keep the existing approval and worker admission rechecks and
deduplication. Continuation never admits a delivery.
