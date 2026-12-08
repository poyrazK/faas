from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_browser_access import PreviewBrowserAccess
    from ..models.preview_browser_check import PreviewBrowserCheck


T = TypeVar("T", bound="PreviewBrowserCheckGrant")


@_attrs_define
class PreviewBrowserCheckGrant:
    """A private browser check and its temporary access URLs when the check starts."""

    check: PreviewBrowserCheck
    """Browser verification tied to the selected release or PR workload set and GitHub Actions run."""
    access_url: str | Unset = UNSET
    probe_path: str | Unset = UNSET
    """App-relative identity probe path for the grant's single deployment."""
    workload_access: list[PreviewBrowserAccess] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        check = self.check.to_dict()

        access_url = self.access_url

        probe_path = self.probe_path

        workload_access: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.workload_access, Unset):
            workload_access = []
            for workload_access_item_data in self.workload_access:
                workload_access_item = workload_access_item_data.to_dict()
                workload_access.append(workload_access_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "check": check,
            }
        )
        if access_url is not UNSET:
            field_dict["access_url"] = access_url
        if probe_path is not UNSET:
            field_dict["probe_path"] = probe_path
        if workload_access is not UNSET:
            field_dict["workload_access"] = workload_access

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_browser_access import PreviewBrowserAccess
        from ..models.preview_browser_check import PreviewBrowserCheck

        d = dict(src_dict)
        check = PreviewBrowserCheck.from_dict(d.pop("check"))

        access_url = d.pop("access_url", UNSET)

        probe_path = d.pop("probe_path", UNSET)

        _workload_access = d.pop("workload_access", UNSET)
        workload_access: list[PreviewBrowserAccess] | Unset = UNSET
        if _workload_access is not UNSET:
            workload_access = []
            for workload_access_item_data in _workload_access:
                workload_access_item = PreviewBrowserAccess.from_dict(workload_access_item_data)

                workload_access.append(workload_access_item)

        preview_browser_check_grant = cls(
            check=check,
            access_url=access_url,
            probe_path=probe_path,
            workload_access=workload_access,
        )

        preview_browser_check_grant.additional_properties = d
        return preview_browser_check_grant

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
