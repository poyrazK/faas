from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_feedback_resolution import PreviewFeedbackResolution


T = TypeVar("T", bound="PreviewFeedbackThread")


@_attrs_define
class PreviewFeedbackThread:
    """A review comment tied to an exact preview deployment and page."""

    id: UUID
    path: str
    note: str
    """Untrusted reviewer text."""
    commit_sha: str
    deployment_id: UUID
    created_at: datetime.datetime
    resolution: PreviewFeedbackResolution | Unset = UNSET
    """The replacement deployment and commit that resolve a feedback thread."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        path = self.path

        note = self.note

        commit_sha = self.commit_sha

        deployment_id = str(self.deployment_id)

        created_at = self.created_at.isoformat()

        resolution: dict[str, Any] | Unset = UNSET
        if not isinstance(self.resolution, Unset):
            resolution = self.resolution.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "path": path,
                "note": note,
                "commit_sha": commit_sha,
                "deployment_id": deployment_id,
                "created_at": created_at,
            }
        )
        if resolution is not UNSET:
            field_dict["resolution"] = resolution

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_feedback_resolution import PreviewFeedbackResolution

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        path = d.pop("path")

        note = d.pop("note")

        commit_sha = d.pop("commit_sha")

        deployment_id = UUID(d.pop("deployment_id"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        _resolution = d.pop("resolution", UNSET)
        resolution: PreviewFeedbackResolution | Unset
        if isinstance(_resolution, Unset):
            resolution = UNSET
        else:
            resolution = PreviewFeedbackResolution.from_dict(_resolution)

        preview_feedback_thread = cls(
            id=id,
            path=path,
            note=note,
            commit_sha=commit_sha,
            deployment_id=deployment_id,
            created_at=created_at,
            resolution=resolution,
        )

        preview_feedback_thread.additional_properties = d
        return preview_feedback_thread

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
