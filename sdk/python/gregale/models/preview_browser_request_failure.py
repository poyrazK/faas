from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_browser_request_failure_lookup import PreviewBrowserRequestFailureLookup


T = TypeVar("T", bound="PreviewBrowserRequestFailure")


@_attrs_define
class PreviewBrowserRequestFailure:
    """The first failed GET observed under the browser grant. Present with preview diagnostic access."""

    workload: str
    workload_app: str
    deployment_id: str
    http_status: int
    lookup: PreviewBrowserRequestFailureLookup
    diagnostics_url: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        workload = self.workload

        workload_app = self.workload_app

        deployment_id = self.deployment_id

        http_status = self.http_status

        lookup = self.lookup.to_dict()

        diagnostics_url = self.diagnostics_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "workload": workload,
                "workload_app": workload_app,
                "deployment_id": deployment_id,
                "http_status": http_status,
                "lookup": lookup,
            }
        )
        if diagnostics_url is not UNSET:
            field_dict["diagnostics_url"] = diagnostics_url

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_browser_request_failure_lookup import PreviewBrowserRequestFailureLookup

        d = dict(src_dict)
        workload = d.pop("workload")

        workload_app = d.pop("workload_app")

        deployment_id = d.pop("deployment_id")

        http_status = d.pop("http_status")

        lookup = PreviewBrowserRequestFailureLookup.from_dict(d.pop("lookup"))

        diagnostics_url = d.pop("diagnostics_url", UNSET)

        preview_browser_request_failure = cls(
            workload=workload,
            workload_app=workload_app,
            deployment_id=deployment_id,
            http_status=http_status,
            lookup=lookup,
            diagnostics_url=diagnostics_url,
        )

        preview_browser_request_failure.additional_properties = d
        return preview_browser_request_failure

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
