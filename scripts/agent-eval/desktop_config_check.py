#!/usr/bin/env python3
"""check-config for the config-fix desktop task: checks ~/app/config.ini and
reports its first problem only, with what to do, so the agent must run it,
fix one thing in the editor, and run it again until it prints OK."""

import configparser
import os
import sys

PATH = os.path.expanduser("~/app/config.ini")


def problem(text):
    cfg = configparser.ConfigParser()
    try:
        cfg.read_string(text)
    except configparser.Error as e:
        return f"config.ini does not parse: {e}"
    lines = text.splitlines()

    def line_of(key):
        return next((i + 1 for i, l in enumerate(lines) if l.split("=")[0].strip() == key), 0)

    server = cfg["server"] if cfg.has_section("server") else {}
    for k in server:
        if k not in ("host", "port", "timeout"):
            hint = " (did you mean 'timeout'?)" if k == "timout" else ""
            return f"line {line_of(k)}: [server] has an unknown key '{k}'{hint}"
    port = server.get("port", "")
    if not port.isdigit() or not 1 <= int(port) <= 65535:
        return f"line {line_of('port')}: port {port} is out of range 1-65535 (this service listens on 8080)"
    if not cfg.has_section("db") or "sslmode" not in cfg["db"]:
        return f"[db] has no sslmode: production needs it; add the line 'sslmode = require' right after the line 'pool = {cfg.get('db', 'pool', fallback='')}'"
    level = cfg.get("log", "level", fallback="")
    if level not in ("debug", "info", "warn", "error"):
        return f"line {line_of('level')}: log level '{level}' is not one of debug, info, warn, error ('verbose' is now called 'debug')"
    return None


def main():
    try:
        text = open(PATH).read()
    except OSError as e:
        print(f"check-config: {e}")
        return 1
    why = problem(text)
    if why:
        print(f"check-config: {why}")
        return 1
    print("check-config: OK")
    return 0


if __name__ == "__main__":
    sys.exit(main())
