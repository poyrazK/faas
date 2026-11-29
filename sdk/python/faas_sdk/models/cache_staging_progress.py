from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="CacheStagingProgress")


@_attrs_define
class CacheStagingProgress:
    """How many serving gateways have staged the responses for this promotion attempt."""

    prepared: bool
    """Whether this attempt has a valid snapshot awaiting promotion."""
    ready_gateways: int
    serving_gateways: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        prepared = self.prepared

        ready_gateways = self.ready_gateways

        serving_gateways = self.serving_gateways

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "prepared": prepared,
                "ready_gateways": ready_gateways,
                "serving_gateways": serving_gateways,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        prepared = d.pop("prepared")

        ready_gateways = d.pop("ready_gateways")

        serving_gateways = d.pop("serving_gateways")

        cache_staging_progress = cls(
            prepared=prepared,
            ready_gateways=ready_gateways,
            serving_gateways=serving_gateways,
        )

        cache_staging_progress.additional_properties = d
        return cache_staging_progress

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
