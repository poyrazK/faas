from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="PreviewReleaseChoice")


@_attrs_define
class PreviewReleaseChoice:
    """A matching app and deployment offered by a preview lookup for a commit."""

    app: str
    app_id: UUID
    preview_app: str
    pr_number: int
    """Zero for a repository preview without a pull request."""
    deployment_id: UUID
    status: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        app_id = str(self.app_id)

        preview_app = self.preview_app

        pr_number = self.pr_number

        deployment_id = str(self.deployment_id)

        status = self.status

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "app_id": app_id,
                "preview_app": preview_app,
                "pr_number": pr_number,
                "deployment_id": deployment_id,
                "status": status,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        app = d.pop("app")

        app_id = UUID(d.pop("app_id"))

        preview_app = d.pop("preview_app")

        pr_number = d.pop("pr_number")

        deployment_id = UUID(d.pop("deployment_id"))

        status = d.pop("status")

        preview_release_choice = cls(
            app=app,
            app_id=app_id,
            preview_app=preview_app,
            pr_number=pr_number,
            deployment_id=deployment_id,
            status=status,
        )

        preview_release_choice.additional_properties = d
        return preview_release_choice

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
