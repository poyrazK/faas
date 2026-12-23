from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="DatabaseSwitchHealthPolicy")


@_attrs_define
class DatabaseSwitchHealthPolicy:
    """Health criteria fixed at the start of a coordinated rollback. Omit the policy to use the defaults."""

    timeout_seconds: int
    """Total verification window in seconds. Defaults to 120."""
    stabilize_seconds: int
    """Minimum elapsed time between the first and last passing rounds. Defaults to 30."""
    consecutive_successes: int
    """Minimum number of consecutive successful rounds. Defaults to 3."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        timeout_seconds = self.timeout_seconds

        stabilize_seconds = self.stabilize_seconds

        consecutive_successes = self.consecutive_successes

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "timeout_seconds": timeout_seconds,
                "stabilize_seconds": stabilize_seconds,
                "consecutive_successes": consecutive_successes,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        timeout_seconds = d.pop("timeout_seconds")

        stabilize_seconds = d.pop("stabilize_seconds")

        consecutive_successes = d.pop("consecutive_successes")

        database_switch_health_policy = cls(
            timeout_seconds=timeout_seconds,
            stabilize_seconds=stabilize_seconds,
            consecutive_successes=consecutive_successes,
        )

        database_switch_health_policy.additional_properties = d
        return database_switch_health_policy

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
