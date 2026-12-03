from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.startup_probe_failure_method import StartupProbeFailureMethod, check_startup_probe_failure_method

T = TypeVar("T", bound="StartupProbeFailure")


@_attrs_define
class StartupProbeFailure:
    """A non-2xx HTTP response observed by the deployment's startup probe. This is not a post-start readiness or liveness
    result.

    """

    method: StartupProbeFailureMethod
    path: str
    http_status: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        method: str = self.method

        path = self.path

        http_status = self.http_status

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "method": method,
                "path": path,
                "http_status": http_status,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        method = check_startup_probe_failure_method(d.pop("method"))

        path = d.pop("path")

        http_status = d.pop("http_status")

        startup_probe_failure = cls(
            method=method,
            path=path,
            http_status=http_status,
        )

        startup_probe_failure.additional_properties = d
        return startup_probe_failure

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
