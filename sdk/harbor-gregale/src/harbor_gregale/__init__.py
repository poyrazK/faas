"""Gregale sandbox sessions as a Harbor environment.

    harbor run -d terminal-bench@2.0 -a claude-code -m ... --env harbor_gregale:GregaleEnvironment
"""

from .environment import GregaleEnvironment, GregaleOptions

__all__ = ["GregaleEnvironment", "GregaleOptions"]
