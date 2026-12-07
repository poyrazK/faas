from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.preview_inspection_method import PreviewInspectionMethod, check_preview_inspection_method
from ..types import UNSET, Unset

T = TypeVar("T", bound="PreviewInspection")


@_attrs_define
class PreviewInspection:
    """Select a serving PR preview workload by PR number or exact deployment UUID."""

    path: str
    """ App-relative request path with an optional query. """
    pr_number: int | Unset = UNSET
    """ Pull request number to resolve or require. """
    deployment_id: str | Unset = UNSET
    """ Exact preview deployment UUID. """
    workload: str | Unset = UNSET
    """ Recorded workload name. Defaults to the root workload. """
    allowed_workload_app_ids: list[str] | Unset = UNSET
    """ Optional app UUIDs that restrict both the preview root and selected workload. """
    method: PreviewInspectionMethod | Unset = "GET"
    trace: bool | Unset = UNSET
    """ Capture request diagnostics for this preview response. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        path = self.path

        pr_number = self.pr_number

        deployment_id = self.deployment_id

        workload = self.workload

        allowed_workload_app_ids: list[str] | Unset = UNSET
        if not isinstance(self.allowed_workload_app_ids, Unset):
            allowed_workload_app_ids = self.allowed_workload_app_ids

        method: str | Unset = UNSET
        if not isinstance(self.method, Unset):
            method = self.method

        trace = self.trace

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "path": path,
            }
        )
        if pr_number is not UNSET:
            field_dict["pr_number"] = pr_number
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if workload is not UNSET:
            field_dict["workload"] = workload
        if allowed_workload_app_ids is not UNSET:
            field_dict["allowed_workload_app_ids"] = allowed_workload_app_ids
        if method is not UNSET:
            field_dict["method"] = method
        if trace is not UNSET:
            field_dict["trace"] = trace

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        path = d.pop("path")

        pr_number = d.pop("pr_number", UNSET)

        deployment_id = d.pop("deployment_id", UNSET)

        workload = d.pop("workload", UNSET)

        allowed_workload_app_ids = cast(list[str], d.pop("allowed_workload_app_ids", UNSET))

        _method = d.pop("method", UNSET)
        method: PreviewInspectionMethod | Unset
        if isinstance(_method, Unset):
            method = UNSET
        else:
            method = check_preview_inspection_method(_method)

        trace = d.pop("trace", UNSET)

        preview_inspection = cls(
            path=path,
            pr_number=pr_number,
            deployment_id=deployment_id,
            workload=workload,
            allowed_workload_app_ids=allowed_workload_app_ids,
            method=method,
            trace=trace,
        )

        preview_inspection.additional_properties = d
        return preview_inspection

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
