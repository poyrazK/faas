from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

T = TypeVar("T", bound="PreviewBrowserRequirement")


@_attrs_define
class PreviewBrowserRequirement:
    """Current passing browser check to require for the project. Provide this field on its own in the policy patch."""

    preview: str
    """ Root PR preview slug for the app. """
    check_id: str
    """ ID of the current passing browser check. """

    def to_dict(self) -> dict[str, Any]:
        preview = self.preview

        check_id = self.check_id

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "preview": preview,
                "check_id": check_id,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        preview = d.pop("preview")

        check_id = d.pop("check_id")

        preview_browser_requirement = cls(
            preview=preview,
            check_id=check_id,
        )

        return preview_browser_requirement
