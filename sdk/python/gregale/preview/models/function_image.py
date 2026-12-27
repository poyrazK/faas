from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="FunctionImage")


@_attrs_define
class FunctionImage:
    """What a function adds to its runtime's base image. Packages install first, then the commands run in order, as root in
    the build, before the function's source is copied in.

    """

    packages: list[str] | Unset = UNSET
    """System packages of the runtime's distribution: Debian on node24 and python312, Alpine on node22 and
    go124-alpine, Wolfi on python313. An entry may pin the distribution's version as name=version."""
    run: list[str] | Unset = UNSET
    """Shell commands, one image layer each."""

    def to_dict(self) -> dict[str, Any]:
        packages: list[str] | Unset = UNSET
        if not isinstance(self.packages, Unset):
            packages = self.packages

        run: list[str] | Unset = UNSET
        if not isinstance(self.run, Unset):
            run = self.run

        field_dict: dict[str, Any] = {}

        field_dict.update({})
        if packages is not UNSET:
            field_dict["packages"] = packages
        if run is not UNSET:
            field_dict["run"] = run

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        packages = cast(list[str], d.pop("packages", UNSET))

        run = cast(list[str], d.pop("run", UNSET))

        function_image = cls(
            packages=packages,
            run=run,
        )

        return function_image
