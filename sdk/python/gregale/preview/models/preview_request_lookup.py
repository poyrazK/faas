from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="PreviewRequestLookup")


@_attrs_define
class PreviewRequestLookup:
    """The app, workload, deployment and request identifiers used to retrieve retained preview diagnostics."""

    app: str
    """Production parent app slug."""
    workload_app: str
    """Production workload app slug."""
    deployment_id: str
    """Deployment UUID recorded on the retained preview request."""
    request_id: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        workload_app = self.workload_app

        deployment_id = self.deployment_id

        request_id = self.request_id

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "workload_app": workload_app,
                "deployment_id": deployment_id,
                "request_id": request_id,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app = d.pop("app")

        workload_app = d.pop("workload_app")

        deployment_id = d.pop("deployment_id")

        request_id = d.pop("request_id")

        preview_request_lookup = cls(
            app=app,
            workload_app=workload_app,
            deployment_id=deployment_id,
            request_id=request_id,
        )

        preview_request_lookup.additional_properties = d
        return preview_request_lookup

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
