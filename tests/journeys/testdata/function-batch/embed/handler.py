import asyncio

# The journey copies the SDK's wrapper into sdk_source, so it checks the
# source tree's version rather than the last published one.
from sdk_source._function_batch import batched

config = {"runtime": "python313", "concurrency": 4}


@batched(max_size=4, wait_ms=500)
async def handler(events, contexts):
    await asyncio.sleep(0.01)
    return [
        ValueError("bad item") if e["path"] == "/bad" else {"status": 200, "body": {"probe": "gregale-e2e-batch", "size": len(events)}}
        for e in events
    ]
