import asyncio

# The journey copies the SDK's wrapper next to this file, so it checks the
# source tree's version rather than the last published one.
from _function_batch import batched

config = {"concurrency": 4}


@batched(max_size=4, wait_ms=500)
async def handler(events, contexts):
    await asyncio.sleep(0.01)
    return [
        ValueError("bad item") if e["path"] == "/bad" else {"status": 200, "body": {"probe": "gregale-e2e-batch", "size": len(events)}}
        for e in events
    ]
