from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_diff_feature_flags import ReleaseDiffFeatureFlags


T = TypeVar("T", bound="ProjectReleaseFlagPublication")


@_attrs_define
class ProjectReleaseFlagPublication:
    """Environment flag publication and its redacted comparison with the previous version."""

    version: int
    published_at: datetime.datetime
    diff: ReleaseDiffFeatureFlags
    """ Redacted changes to the published flag bundles pinned at first traffic for the selected deployments. """
    restored_from: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        version = self.version

        published_at = self.published_at.isoformat()

        diff = self.diff.to_dict()

        restored_from = self.restored_from

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "version": version,
                "published_at": published_at,
                "diff": diff,
            }
        )
        if restored_from is not UNSET:
            field_dict["restored_from"] = restored_from

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_feature_flags import ReleaseDiffFeatureFlags

        d = dict(src_dict)
        version = d.pop("version")

        published_at = datetime.datetime.fromisoformat(d.pop("published_at"))

        diff = ReleaseDiffFeatureFlags.from_dict(d.pop("diff"))

        restored_from = d.pop("restored_from", UNSET)

        project_release_flag_publication = cls(
            version=version,
            published_at=published_at,
            diff=diff,
            restored_from=restored_from,
        )

        project_release_flag_publication.additional_properties = d
        return project_release_flag_publication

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
