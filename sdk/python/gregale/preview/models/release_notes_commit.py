from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseNotesCommit")


@_attrs_define
class ReleaseNotesCommit:
    """One commit of a release."""

    sha: str
    subject: str
    url: str
    author: str | Unset = UNSET
    """GitHub login or commit author name; never an email address."""
    pull_request: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        sha = self.sha

        subject = self.subject

        url = self.url

        author = self.author

        pull_request = self.pull_request

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "sha": sha,
                "subject": subject,
                "url": url,
            }
        )
        if author is not UNSET:
            field_dict["author"] = author
        if pull_request is not UNSET:
            field_dict["pull_request"] = pull_request

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        sha = d.pop("sha")

        subject = d.pop("subject")

        url = d.pop("url")

        author = d.pop("author", UNSET)

        pull_request = d.pop("pull_request", UNSET)

        release_notes_commit = cls(
            sha=sha,
            subject=subject,
            url=url,
            author=author,
            pull_request=pull_request,
        )

        release_notes_commit.additional_properties = d
        return release_notes_commit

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
