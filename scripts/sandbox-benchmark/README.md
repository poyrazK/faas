# Sandbox benchmark

Measures what a customer waits for, the same way for Gregale, E2B, Daytona and
Vercel Sandbox:

| Measurement | From | Until |
|---|---|---|
| Start | the call that creates a sandbox | its first command has answered |
| Resume | the call that resumes a paused sandbox | a command finds the file from before the pause |
| Burst | many create calls at the same moment | each first command has answered |

Each service is used through its own Python SDK, as its documentation shows and
with its default sandbox. `providers.py` holds all the code that differs.

## Run it

You need an account and an API key at every service you compare. **It creates
real sandboxes, which cost money**: 81 at each service with the defaults, up to
10 at once. Nothing starts without `--yes`.

```sh
python3 -m venv venv && . venv/bin/activate
pip install -r requirements.txt ../../sdk/sandbox-e2b-python
export GREGALE_API_KEY=... E2B_API_KEY=... DAYTONA_API_KEY=...
export VERCEL_TOKEN=... VERCEL_TEAM_ID=... VERCEL_PROJECT_ID=...
python3 benchmark.py run --location "AWS us-east-1" --yes
python3 benchmark.py report result.json
```

Compare a few services with `--providers gregale,e2b`. For a quick try, use
`--starts 2 --resumes 1 --burst-size 0`. Give every service the same memory with
`--memory-mb 1024`; some then start more slowly than with their default.

Your plan must allow the burst and, for resume, a sandbox that can pause. A
service that refuses because of your plan counts as failed, so choose a
`--burst-size` that every plan allows.

## Read the result

- **Success comes first.** The interval says how sure the rate is: 30 of 30 still
  allows a true rate of 89%. Do not claim a difference when two intervals
  overlap.
- p50 and p95 are of the attempts that succeeded. A service that fails its slow
  attempts looks faster, so read them with the success rate.
- Failed attempts are kept with their error and are not repeated. Retries inside
  an SDK count as time.
- The services take turns in a random order, so a slow moment on the network
  does not hit only one. `--seed` repeats an order.

## Limits

- The network between your machine and each service is part of every number, and
  the services are not in the same place. Run it from more than one location and
  name them.
- The default sandboxes differ in CPU and memory. The report shows both.
- Vercel resumes a sandbox from its saved files, so its processes are gone; the
  others bring back a running process. The report shows which kept it.
- Vercel's sandboxes are persistent by default. Only the resume test uses that;
  the others turn it off, as Vercel's documentation advises for one-off work.
- Vercel couples memory to CPUs (2 GB each) and may refuse `--memory-mb`.
- It is one moment. Repeat it on several days before you publish numbers.
- It does not measure price, disk, or how fast the sandbox computes.

If you publish a result, publish its `result.json` too: it has every sample. It
holds no keys. Sandboxes that could not be deleted are listed at the end, and the
command then fails. Delete them yourself, because a paused one may never expire.

A create call that fails can still leave a sandbox, and the benchmark never
learns its ID. It prints how many creates failed at each service. Look in your
account for those: a persistent Gregale sandbox has no expiry.
