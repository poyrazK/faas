from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="ReleaseDiffServingRelease")


@_attrs_define
class ReleaseDiffServingRelease:
    """A release that held traffic before the target first received it."""

    deployment_id: UUID
    revision: int
    scope: str
    traffic_percent: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = str(self.deployment_id)

        revision = self.revision

        scope = self.scope

        traffic_percent = self.traffic_percent

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
                "revision": revision,
                "scope": scope,
                "traffic_percent": traffic_percent,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        deployment_id = UUID(d.pop("deployment_id"))

        revision = d.pop("revision")

        scope = d.pop("scope")

        traffic_percent = d.pop("traffic_percent")

        release_diff_serving_release = cls(
            deployment_id=deployment_id,
            revision=revision,
            scope=scope,
            traffic_percent=traffic_percent,
        )

        release_diff_serving_release.additional_properties = d
        return release_diff_serving_release

    @property
    def additional_keys(self) -> list[str]:
        return list(self.additional_properties.keys())

    def __getitem__(self, key: str) -> Any:
        return self.additional_properties[key]

    def __setitem__(self, key: str, value: Any) -> None:
        self.additional_properties[key] = value

    def __delitem__(self, key: str) -> None:
        del self.additional_properties[key]

    def __contains__(self, key: str) -> bool:
        return key in self.additional_properties
