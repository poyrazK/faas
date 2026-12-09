"""Run the isolated private preview and production response fixture."""

import socket
import sys
from collections import Counter
from pathlib import Path
from threading import Lock

import uvicorn
from fastapi import FastAPI, HTTPException, Request, Response

app = FastAPI()
catalog_requests = Counter()
catalog_lock = Lock()


@app.get("/ready")
def ready():
    return {"ready": True}


@app.get("/fixture/catalog-requests")
def request_count():
    with catalog_lock:
        return {"count": catalog_requests.total()}


@app.get("/native/{release}/{check}/{status}")
def native_response_check(release: str, check: str, status: int, request: Request, response: Response):
    if request.headers.get("X-Fixture-Authorization") != "private-preview":
        raise HTTPException(401, "Private fixture")
    trace_id = request.headers["Traceparent"].split("-")[1]
    request_id = request.headers["X-Faas-Request-Id"]
    print(f"{request_id} {trace_id} {release}", flush=True)
    response.status_code = status
    return {"check": check, "release": release}


@app.get("/{release}/healthz")
def health(release: str, request: Request, response: Response):
    if request.headers.get("X-Fixture-Authorization") != "private-preview":
        raise HTTPException(401, "Private fixture")
    response.headers["X-Faas-Deployment-Id"] = release
    return {"ready": True}


@app.get("/{release}/catalog")
def catalog(release: str, request: Request, response: Response):
    with catalog_lock:
        catalog_requests[release] += 1
    credential = request.headers.get("X-Fixture-Authorization")
    if credential not in {"private-preview", "production", "production-failure", "production-unavailable"}:
        raise HTTPException(401, "Private fixture")
    response.headers["X-Faas-Deployment-Id"] = release
    if credential == "production-failure":
        response.status_code = 500
        return {"title": "Catalog ready", "release": release, "error_class": "http_5xx"}
    if credential == "production-unavailable":
        response.status_code = 503
        message = "Catalog unavailable. Contact private@example.test. <b>Fixture log</b>"
        print(message, flush=True)
        response.headers["X-Fixture-Runtime-Log"] = message
        return {"title": "Catalog unavailable", "release": release, "error_class": "http_5xx"}
    return {"title": "Catalog ready", "release": release}


if __name__ == "__main__":
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        url = f"http://127.0.0.1:{listener.getsockname()[1]}"
        Path(sys.argv[1]).write_text(url)
        uvicorn.Server(uvicorn.Config(app, log_level="error")).run(sockets=[listener])
