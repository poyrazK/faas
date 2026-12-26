#!/usr/bin/env python3
"""Unit test for boot_contract_needed.sh."""
import pathlib
import subprocess
import tempfile
import unittest

SCRIPT = pathlib.Path(__file__).with_name("boot_contract_needed.sh")


def needed(*paths: str) -> bool:
    with tempfile.NamedTemporaryFile("w", suffix=".txt") as f:
        f.write("".join(p + "\n" for p in paths))
        f.flush()
        run = subprocess.run([SCRIPT, f.name], capture_output=True, text=True)
    assert run.returncode in (0, 1), run
    return run.returncode == 0


class NeededTest(unittest.TestCase):
    def test_boot_inputs(self):
        for path in ("cmd/imaged/config.go", "pkg/apid/apidserver/server.go", "pkg/apid/projectaccess/routes.go",
                     "pkg/daemonunitspec/apid.go", "deploy/ansible/roles/control_plane_service/tasks/main.yml",
                     "migrations/20261225000000100_x.sql", "go.mod", "cmd/e2e/boot_contract_test.go",
                     ".github/workflows/ci-light.yml"):
            self.assertTrue(needed("docs/a.md", path), path)

    def test_other_changes(self):
        for path in ("docs/a.md", "cmd/gregale/main.go", "pkg/sched/engine.go", "pkg/imaged/x_test.go",
                     "pkg/apid/apidserver/handlers_apps.go", "cmd/e2e/deploy_e2e_test.go"):
            self.assertFalse(needed(path), path)
        self.assertFalse(needed())


if __name__ == "__main__":
    unittest.main()
