"""Three tools over one Gregale sandbox. Each framework file wraps them."""

from gregale_sandbox_e2b import CommandExitException, Sandbox, SandboxException

# Limits are yours, not the model's.
COMMAND_SECONDS = 120
MAX_CHARS = 20_000

INSTRUCTIONS = (
    "You work in a Linux sandbox. Its files live in /workspace. "
    "Write files and run commands there, and check your work by running it."
)


def open_sandbox() -> Sandbox:
    """A session that ends with its `with` block. It reads GREGALE_API_KEY."""
    return Sandbox.create("base", network="registries")


class SandboxTools:
    def __init__(self, sandbox: Sandbox) -> None:
        self.sandbox = sandbox

    def run_command(self, command: str) -> str:
        """Run a shell command in /workspace and return its exit code and output."""
        try:
            done = self.sandbox.commands.run(command, cwd="/workspace", timeout=COMMAND_SECONDS)
        except CommandExitException as failed:
            # A failing command is an answer the model can act on.
            done = failed
        except SandboxException as err:
            return f"error: {err}"
        note = f"\nerror: {done.error}" if done.error else ""
        return _clip(f"exit code {done.exit_code}{note}\nstdout:\n{done.stdout}\nstderr:\n{done.stderr}")

    def read_file(self, path: str) -> str:
        """Read a text file from /workspace."""
        try:
            return _clip(self.sandbox.files.read(path))
        except SandboxException as err:
            return f"error: {err}"

    def write_file(self, path: str, content: str) -> str:
        """Create or replace a text file in /workspace."""
        try:
            self.sandbox.files.write(path, content)
        except SandboxException as err:
            return f"error: {err}"
        return f"wrote {path}"


def _clip(text: str) -> str:
    if len(text) <= MAX_CHARS:
        return text
    half = MAX_CHARS // 2
    return f"{text[:half]}\n... {len(text) - MAX_CHARS} characters left out ...\n{text[-half:]}"
