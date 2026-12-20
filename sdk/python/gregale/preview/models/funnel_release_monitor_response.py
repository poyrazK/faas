from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.funnel_release_monitor import FunnelReleaseMonitor


T = TypeVar("T", bound="FunnelReleaseMonitorResponse")


@_attrs_define
class FunnelReleaseMonitorResponse:
    """Funnel release monitor response."""

    monitor: FunnelReleaseMonitor | None
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from ..models.funnel_release_monitor import FunnelReleaseMonitor

        monitor: dict[str, Any] | None
        if isinstance(self.monitor, FunnelReleaseMonitor):
            monitor = self.monitor.to_dict()
        else:
            monitor = self.monitor

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "monitor": monitor,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.funnel_release_monitor import FunnelReleaseMonitor

        d = dict(src_dict)

        def _parse_monitor(data: object) -> FunnelReleaseMonitor | None:
            if data is None:
                return data
            try:
                if not isinstance(data, dict):
                    raise TypeError()
                monitor_type_0 = FunnelReleaseMonitor.from_dict(data)

                return monitor_type_0
            except (TypeError, ValueError, AttributeError, KeyError):
                pass
            return cast(FunnelReleaseMonitor | None, data)

        monitor = _parse_monitor(d.pop("monitor"))

        funnel_release_monitor_response = cls(
            monitor=monitor,
        )

        funnel_release_monitor_response.additional_properties = d
        return funnel_release_monitor_response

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
