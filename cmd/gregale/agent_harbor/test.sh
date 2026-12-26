#!/bin/bash
# If the check itself breaks, it writes no reward and Harbor reports an error.
exec python3 -I /tests/check.py
