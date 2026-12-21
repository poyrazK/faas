from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="StagedPreviewRouteRequest")


@_attrs_define
class StagedPreviewRouteRequest:
    """The selected candidate and current serving release for a staged route check."""

    url: str
    path: str
    """Original app-relative GET path without a query."""
    deployment_id: str
    """Exact staged production deployment ID from the comparison."""
    allowed_app_ids: list[str] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        url = self.url

        path = self.path

        deployment_id = self.deployment_id

        allowed_app_ids: list[str] | Unset = UNSET
        if not isinstance(self.allowed_app_ids, Unset):
            allowed_app_ids = self.allowed_app_ids

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "url": url,
                "path": path,
                "deployment_id": deployment_id,
            }
        )
        if allowed_app_ids is not UNSET:
            field_dict["allowed_app_ids"] = allowed_app_ids

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        url = d.pop("url")

        path = d.pop("path")

        deployment_id = d.pop("deployment_id")

        allowed_app_ids = cast(list[str], d.pop("allowed_app_ids", UNSET))

        staged_preview_route_request = cls(
            url=url,
            path=path,
            deployment_id=deployment_id,
            allowed_app_ids=allowed_app_ids,
        )

        staged_preview_route_request.additional_properties = d
        return staged_preview_route_request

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
