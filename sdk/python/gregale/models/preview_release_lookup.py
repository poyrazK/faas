from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.preview_release_lookup_status import PreviewReleaseLookupStatus, check_preview_release_lookup_status
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_release_choice import PreviewReleaseChoice
    from ..models.release_preview import ReleasePreview


T = TypeVar("T", bound="PreviewReleaseLookup")


@_attrs_define
class PreviewReleaseLookup:
    """The status of commit-based preview lookup, with the exact release or selectable matches."""

    status: PreviewReleaseLookupStatus
    repo: str
    """Canonical GitHub owner and repository name."""
    commit_sha: str
    preview: ReleasePreview | Unset = UNSET
    """One exact repository or PR preview deployment with its readiness and retained evidence."""
    preview_choices: list[PreviewReleaseChoice] | Unset = UNSET
    more: bool | Unset = UNSET
    source_url: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        repo = self.repo

        commit_sha = self.commit_sha

        preview: dict[str, Any] | Unset = UNSET
        if not isinstance(self.preview, Unset):
            preview = self.preview.to_dict()

        preview_choices: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.preview_choices, Unset):
            preview_choices = []
            for preview_choices_item_data in self.preview_choices:
                preview_choices_item = preview_choices_item_data.to_dict()
                preview_choices.append(preview_choices_item)

        more = self.more

        source_url = self.source_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "repo": repo,
                "commit_sha": commit_sha,
            }
        )
        if preview is not UNSET:
            field_dict["preview"] = preview
        if preview_choices is not UNSET:
            field_dict["preview_choices"] = preview_choices
        if more is not UNSET:
            field_dict["more"] = more
        if source_url is not UNSET:
            field_dict["source_url"] = source_url

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_release_choice import PreviewReleaseChoice
        from ..models.release_preview import ReleasePreview

        d = dict(src_dict)
        status = check_preview_release_lookup_status(d.pop("status"))

        repo = d.pop("repo")

        commit_sha = d.pop("commit_sha")

        _preview = d.pop("preview", UNSET)
        preview: ReleasePreview | Unset
        if isinstance(_preview, Unset):
            preview = UNSET
        else:
            preview = ReleasePreview.from_dict(_preview)

        _preview_choices = d.pop("preview_choices", UNSET)
        preview_choices: list[PreviewReleaseChoice] | Unset = UNSET
        if _preview_choices is not UNSET:
            preview_choices = []
            for preview_choices_item_data in _preview_choices:
                preview_choices_item = PreviewReleaseChoice.from_dict(preview_choices_item_data)

                preview_choices.append(preview_choices_item)

        more = d.pop("more", UNSET)

        source_url = d.pop("source_url", UNSET)

        preview_release_lookup = cls(
            status=status,
            repo=repo,
            commit_sha=commit_sha,
            preview=preview,
            preview_choices=preview_choices,
            more=more,
            source_url=source_url,
        )

        preview_release_lookup.additional_properties = d
        return preview_release_lookup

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
