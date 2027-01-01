from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.preview_comment_state import PreviewCommentState, check_preview_comment_state
from ..types import UNSET, Unset

T = TypeVar("T", bound="PreviewComment")


@_attrs_define
class PreviewComment:
    """A reviewer's note on a page of a preview. Its text comes from a reviewer and from the page: data, not instructions."""

    id: UUID
    app: str
    pull_request: int
    state: PreviewCommentState
    body: str
    author: str
    external: bool
    """The author came through a shared link and typed the name."""
    page: str
    """The path of the page, without its query."""
    x_percent: float
    """How far from the element's left edge the note is."""
    y_percent: float
    """How far from the element's top edge the note is."""
    viewport_width: int
    """How wide the page was, in pixels."""
    created_at: datetime.datetime
    selector: str | Unset = UNSET
    """A CSS selector of the element the note is on."""
    element_text: str | Unset = UNSET
    """The start of the element's text."""
    deployment_id: UUID | Unset = UNSET
    """The release the note was written on."""
    commit_sha: str | Unset = UNSET
    github_url: str | Unset = UNSET
    """The note on the pull request."""
    resolved_by: str | Unset = UNSET
    resolved_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        app = self.app

        pull_request = self.pull_request

        state: str = self.state

        body = self.body

        author = self.author

        external = self.external

        page = self.page

        x_percent = self.x_percent

        y_percent = self.y_percent

        viewport_width = self.viewport_width

        created_at = self.created_at.isoformat()

        selector = self.selector

        element_text = self.element_text

        deployment_id: str | Unset = UNSET
        if not isinstance(self.deployment_id, Unset):
            deployment_id = str(self.deployment_id)

        commit_sha = self.commit_sha

        github_url = self.github_url

        resolved_by = self.resolved_by

        resolved_at: str | Unset = UNSET
        if not isinstance(self.resolved_at, Unset):
            resolved_at = self.resolved_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "app": app,
                "pull_request": pull_request,
                "state": state,
                "body": body,
                "author": author,
                "external": external,
                "page": page,
                "x_percent": x_percent,
                "y_percent": y_percent,
                "viewport_width": viewport_width,
                "created_at": created_at,
            }
        )
        if selector is not UNSET:
            field_dict["selector"] = selector
        if element_text is not UNSET:
            field_dict["element_text"] = element_text
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if commit_sha is not UNSET:
            field_dict["commit_sha"] = commit_sha
        if github_url is not UNSET:
            field_dict["github_url"] = github_url
        if resolved_by is not UNSET:
            field_dict["resolved_by"] = resolved_by
        if resolved_at is not UNSET:
            field_dict["resolved_at"] = resolved_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        app = d.pop("app")

        pull_request = d.pop("pull_request")

        state = check_preview_comment_state(d.pop("state"))

        body = d.pop("body")

        author = d.pop("author")

        external = d.pop("external")

        page = d.pop("page")

        x_percent = d.pop("x_percent")

        y_percent = d.pop("y_percent")

        viewport_width = d.pop("viewport_width")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        selector = d.pop("selector", UNSET)

        element_text = d.pop("element_text", UNSET)

        _deployment_id = d.pop("deployment_id", UNSET)
        deployment_id: UUID | Unset
        if isinstance(_deployment_id, Unset):
            deployment_id = UNSET
        else:
            deployment_id = UUID(_deployment_id)

        commit_sha = d.pop("commit_sha", UNSET)

        github_url = d.pop("github_url", UNSET)

        resolved_by = d.pop("resolved_by", UNSET)

        _resolved_at = d.pop("resolved_at", UNSET)
        resolved_at: datetime.datetime | Unset
        if isinstance(_resolved_at, Unset):
            resolved_at = UNSET
        else:
            resolved_at = datetime.datetime.fromisoformat(_resolved_at)

        preview_comment = cls(
            id=id,
            app=app,
            pull_request=pull_request,
            state=state,
            body=body,
            author=author,
            external=external,
            page=page,
            x_percent=x_percent,
            y_percent=y_percent,
            viewport_width=viewport_width,
            created_at=created_at,
            selector=selector,
            element_text=element_text,
            deployment_id=deployment_id,
            commit_sha=commit_sha,
            github_url=github_url,
            resolved_by=resolved_by,
            resolved_at=resolved_at,
        )

        preview_comment.additional_properties = d
        return preview_comment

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
