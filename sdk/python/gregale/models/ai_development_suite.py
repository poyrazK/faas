from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

T = TypeVar("T", bound="AIDevelopmentSuite")


@_attrs_define
class AIDevelopmentSuite:
    """Approved check suite that scoped development credentials are verified against."""

    name: str
    version: int
    digest: str

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        version = self.version

        digest = self.digest

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "name": name,
                "version": version,
                "digest": digest,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        name = d.pop("name")

        version = d.pop("version")

        digest = d.pop("digest")

        ai_development_suite = cls(
            name=name,
            version=version,
            digest=digest,
        )

        return ai_development_suite
