"""Deprecated alias of :mod:`gregale`.

The Gregale Python SDK was imported as ``faas_sdk`` before its first registry
release; it is now ``gregale``. This package keeps old imports working:
``import faas_sdk`` and ``from faas_sdk.<module> import ...`` resolve to the
very same module objects as ``gregale`` and ``gregale.<module>``, so types,
``isinstance`` checks and module state (such as the request context) are
shared between the two names. ``python -m faas_sdk.<module>`` runs
``gregale.<module>``.

The alias exists at run time only: type checkers see ``faas_sdk`` itself (its
top-level names) but not its submodules. Switch imports to ``gregale``; this
alias will be removed in a future major version.
"""

from __future__ import annotations

import importlib
import importlib.abc
import importlib.machinery
import importlib.util
import sys
import warnings
from types import ModuleType

import gregale as _gregale

_OLD = "faas_sdk"
_NEW = "gregale"


def _new_name(fullname: str) -> str:
    return _NEW + fullname[len(_OLD) :]


class _AliasLoader(importlib.abc.MetaPathFinder, importlib.abc.InspectLoader):
    """Serves ``faas_sdk.<name>`` as the ``gregale.<name>`` module."""

    def find_spec(self, fullname, path=None, target=None):  # noqa: ARG002
        if not fullname.startswith(_OLD + "."):
            return None
        real = importlib.util.find_spec(_new_name(fullname))
        if real is None:
            return None
        spec = importlib.machinery.ModuleSpec(fullname, self, is_package=real.submodule_search_locations is not None)
        if real.submodule_search_locations is not None:
            spec.submodule_search_locations = list(real.submodule_search_locations)
        return spec

    def create_module(self, spec):
        module = importlib.import_module(_new_name(spec.name))
        # importlib sets module.__spec__ to the alias spec after this returns;
        # exec_module puts the module's own spec back.
        self._real_specs[spec.name] = module.__spec__
        return module

    def exec_module(self, module: ModuleType) -> None:
        # The module was executed when gregale.<name> was imported. Restore
        # its own spec so __spec__.parent matches __package__ again.
        real = self._real_specs.pop(module.__spec__.name, None) if module.__spec__ else None
        if real is not None:
            module.__spec__ = real

    # runpy (``python -m faas_sdk.<module>``) asks the loader for code.
    def _real_loader(self, fullname: str):
        real = importlib.util.find_spec(_new_name(fullname))
        if real is None or real.loader is None:
            raise ImportError(f"no module named {_new_name(fullname)!r}", name=fullname)
        return real.loader, _new_name(fullname)

    def get_code(self, fullname):
        loader, name = self._real_loader(fullname)
        return loader.get_code(name)

    def get_source(self, fullname):
        loader, name = self._real_loader(fullname)
        return loader.get_source(name)

    def is_package(self, fullname):
        loader, name = self._real_loader(fullname)
        return loader.is_package(name)

    _real_specs: dict[str, importlib.machinery.ModuleSpec] = {}


if not any(isinstance(f, _AliasLoader) for f in sys.meta_path):
    sys.meta_path.insert(0, _AliasLoader())

warnings.warn(
    "the faas_sdk import name is deprecated; import gregale instead",
    DeprecationWarning,
    stacklevel=2,
)

sys.modules[_OLD] = _gregale
