"""Deprecated alias of :mod:`gregale`.

The Gregale Python SDK was imported as ``faas_sdk`` before its first registry
release; it is now ``gregale``. This package keeps old imports working:
``import faas_sdk`` and ``from faas_sdk.<module> import ...`` resolve to the
very same module objects as ``gregale`` and ``gregale.<module>``, so types,
``isinstance`` checks and module state (such as the request context) are
shared between the two names.

Switch imports to ``gregale``; this alias will be removed in a future major
version.
"""

from __future__ import annotations

import importlib
import importlib.abc
import importlib.machinery
import sys
import warnings
from types import ModuleType

import gregale as _gregale

_OLD = "faas_sdk"
_NEW = "gregale"


class _AliasLoader(importlib.abc.MetaPathFinder, importlib.abc.Loader):
    """Serves ``faas_sdk.<name>`` as the already-imported ``gregale.<name>``."""

    def find_spec(self, fullname, path=None, target=None):  # noqa: ARG002
        if not fullname.startswith(_OLD + "."):
            return None
        return importlib.machinery.ModuleSpec(fullname, self)

    def create_module(self, spec):
        return importlib.import_module(_NEW + spec.name[len(_OLD) :])

    def exec_module(self, module: ModuleType) -> None:
        # The module was executed when gregale.<name> was imported.
        return None


if not any(isinstance(f, _AliasLoader) for f in sys.meta_path):
    sys.meta_path.insert(0, _AliasLoader())

warnings.warn(
    "the faas_sdk import name is deprecated; import gregale instead",
    DeprecationWarning,
    stacklevel=2,
)

sys.modules[_OLD] = _gregale
