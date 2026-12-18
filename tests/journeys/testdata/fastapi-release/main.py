from pathlib import Path

from fastapi import FastAPI

app = FastAPI()
version = Path(__file__).with_name("version.txt").read_text().strip()


@app.get("/")
@app.get("/ready")
def ready():
    return {"version": version}
