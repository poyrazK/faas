from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.release_diff_side import ReleaseDiffSide


T = TypeVar("T", bound="ReleaseDiffRetainedBaseline")


@_attrs_define
class ReleaseDiffRetainedBaseline:
    """Evidence available from an activation receipt after its baseline deployment has been pruned."""

    release: ReleaseDiffSide
    """ One of the two compared releases. """
    runtime_fields: list[str]
    """ Runtime fields covered by this comparison, including fields that are unchanged. """
    unavailable_sections: list[str]
    """ Diff sections for which evidence could not be compared. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        release = self.release.to_dict()

        runtime_fields = self.runtime_fields

        unavailable_sections = self.unavailable_sections

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "release": release,
                "runtime_fields": runtime_fields,
                "unavailable_sections": unavailable_sections,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_side import ReleaseDiffSide

        d = dict(src_dict)
        release = ReleaseDiffSide.from_dict(d.pop("release"))

        runtime_fields = cast(list[str], d.pop("runtime_fields"))

        unavailable_sections = cast(list[str], d.pop("unavailable_sections"))

        release_diff_retained_baseline = cls(
            release=release,
            runtime_fields=runtime_fields,
            unavailable_sections=unavailable_sections,
        )

        release_diff_retained_baseline.additional_properties = d
        return release_diff_retained_baseline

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
