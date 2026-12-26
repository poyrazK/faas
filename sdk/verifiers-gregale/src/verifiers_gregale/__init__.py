"""Gregale sandbox sessions as a runtime of verifiers' RL environments.

[env.agent.runtime]
type = "custom"
import_path = "verifiers_gregale.GregaleBackend"
"""

from .runtime import GregaleBackend, GregaleConfig

__all__ = ["GregaleBackend", "GregaleConfig"]
