from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_preview import ReleasePreview
    from ..models.release_rebuild_choice import ReleaseRebuildChoice


T = TypeVar("T", bound="ReleaseRebuildLookup")


@_attrs_define
class ReleaseRebuildLookup:
    """Authorized preview evidence or rebuild choices resolved from a release link."""

    source_url: str
    choices: list[ReleaseRebuildChoice]
    more: bool | Unset = UNSET
    """Additional accessible receipts match."""
    preview: ReleasePreview | Unset = UNSET
    """One exact repository or PR preview deployment with its readiness and retained evidence."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        source_url = self.source_url

        choices = []
        for choices_item_data in self.choices:
            choices_item = choices_item_data.to_dict()
            choices.append(choices_item)

        more = self.more

        preview: dict[str, Any] | Unset = UNSET
        if not isinstance(self.preview, Unset):
            preview = self.preview.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "source_url": source_url,
                "choices": choices,
            }
        )
        if more is not UNSET:
            field_dict["more"] = more
        if preview is not UNSET:
            field_dict["preview"] = preview

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_preview import ReleasePreview
        from ..models.release_rebuild_choice import ReleaseRebuildChoice

        d = dict(src_dict)
        source_url = d.pop("source_url")

        choices = []
        _choices = d.pop("choices")
        for choices_item_data in _choices:
            choices_item = ReleaseRebuildChoice.from_dict(choices_item_data)

            choices.append(choices_item)

        more = d.pop("more", UNSET)

        _preview = d.pop("preview", UNSET)
        preview: ReleasePreview | Unset
        if isinstance(_preview, Unset):
            preview = UNSET
        else:
            preview = ReleasePreview.from_dict(_preview)

        release_rebuild_lookup = cls(
            source_url=source_url,
            choices=choices,
            more=more,
            preview=preview,
        )

        release_rebuild_lookup.additional_properties = d
        return release_rebuild_lookup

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
