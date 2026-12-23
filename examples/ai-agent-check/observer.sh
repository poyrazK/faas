#!/bin/sh
set -eu
exec ai-agent-check check fixture.json traces.json
