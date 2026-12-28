from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ProjectEnvironmentCloneErrorDetail")


@_attrs_define
class ProjectEnvironmentCloneErrorDetail:
    """Explains a named clone failure code; for a plan limit it carries the limit, the value reached and a docs link."""

    message: str
    limit: int | Unset = UNSET
    observed: int | Unset = UNSET
    docs_url: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        message = self.message

        limit = self.limit

        observed = self.observed

        docs_url = self.docs_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "message": message,
            }
        )
        if limit is not UNSET:
            field_dict["limit"] = limit
        if observed is not UNSET:
            field_dict["observed"] = observed
        if docs_url is not UNSET:
            field_dict["docs_url"] = docs_url

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        message = d.pop("message")

        limit = d.pop("limit", UNSET)

        observed = d.pop("observed", UNSET)

        docs_url = d.pop("docs_url", UNSET)

        project_environment_clone_error_detail = cls(
            message=message,
            limit=limit,
            observed=observed,
            docs_url=docs_url,
        )

        project_environment_clone_error_detail.additional_properties = d
        return project_environment_clone_error_detail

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
