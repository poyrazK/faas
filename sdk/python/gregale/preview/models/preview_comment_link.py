from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="PreviewCommentLink")


@_attrs_define
class PreviewCommentLink:
    """Opens a preview with its comments. Everyone who has the address can use it."""

    url: str
    pull_request: int
    deployment_id: UUID
    """The release the link opens."""
    external: bool
    """Each reviewer types a name."""
    expires_at: datetime.datetime
    commit_sha: str | Unset = UNSET
    author: str | Unset = UNSET
    """The name comments appear under; absent on an external link."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        url = self.url

        pull_request = self.pull_request

        deployment_id = str(self.deployment_id)

        external = self.external

        expires_at = self.expires_at.isoformat()

        commit_sha = self.commit_sha

        author = self.author

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "url": url,
                "pull_request": pull_request,
                "deployment_id": deployment_id,
                "external": external,
                "expires_at": expires_at,
            }
        )
        if commit_sha is not UNSET:
            field_dict["commit_sha"] = commit_sha
        if author is not UNSET:
            field_dict["author"] = author

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        url = d.pop("url")

        pull_request = d.pop("pull_request")

        deployment_id = UUID(d.pop("deployment_id"))

        external = d.pop("external")

        expires_at = datetime.datetime.fromisoformat(d.pop("expires_at"))

        commit_sha = d.pop("commit_sha", UNSET)

        author = d.pop("author", UNSET)

        preview_comment_link = cls(
            url=url,
            pull_request=pull_request,
            deployment_id=deployment_id,
            external=external,
            expires_at=expires_at,
            commit_sha=commit_sha,
            author=author,
        )

        preview_comment_link.additional_properties = d
        return preview_comment_link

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
