# The Python 3.13 runtime's base is Wolfi, so this covers apk as node covers apt.
import subprocess

config = {
    "runtime": "python313",
    "image": {"packages": ["jq"], "run": ["printf 'built %s' \"it's here\" > /opt/journey-marker"]},
}


def handler(event, ctx):
    jq = subprocess.run(["jq", "-rn", "1 + 2"], capture_output=True, text=True, check=True).stdout.strip()
    with open("/opt/journey-marker", encoding="utf-8") as marker:
        return {"status": 200, "body": {"probe": "gregale-e2e-image", "jq": jq, "marker": marker.read()}}
