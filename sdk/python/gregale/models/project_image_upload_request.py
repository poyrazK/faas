from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ProjectImageUploadRequest")


@_attrs_define
class ProjectImageUploadRequest:
    """Body of POST /v1/projects/_image-uploads: a local image staged for one Compose service of a project apply.
    `total_size` must be within the plan's image cap.

    """

    project_slug: str
    workload: str
    """The Compose service name."""
    total_size: int
    sha256_hex: str | Unset = UNSET
    image_name: str | Unset = UNSET
    """The local repository tag, informational only."""
    reuse_image_base: bool | Unset = UNSET
    """The archive leaves out layers of the service app's image base (GET /v1/apps/{app}/image-base); the apply
    rebuilds the full archive from it."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        project_slug = self.project_slug

        workload = self.workload

        total_size = self.total_size

        sha256_hex = self.sha256_hex

        image_name = self.image_name

        reuse_image_base = self.reuse_image_base

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "project_slug": project_slug,
                "workload": workload,
                "total_size": total_size,
            }
        )
        if sha256_hex is not UNSET:
            field_dict["sha256_hex"] = sha256_hex
        if image_name is not UNSET:
            field_dict["image_name"] = image_name
        if reuse_image_base is not UNSET:
            field_dict["reuse_image_base"] = reuse_image_base

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        project_slug = d.pop("project_slug")

        workload = d.pop("workload")

        total_size = d.pop("total_size")

        sha256_hex = d.pop("sha256_hex", UNSET)

        image_name = d.pop("image_name", UNSET)

        reuse_image_base = d.pop("reuse_image_base", UNSET)

        project_image_upload_request = cls(
            project_slug=project_slug,
            workload=workload,
            total_size=total_size,
            sha256_hex=sha256_hex,
            image_name=image_name,
            reuse_image_base=reuse_image_base,
        )

        project_image_upload_request.additional_properties = d
        return project_image_upload_request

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
