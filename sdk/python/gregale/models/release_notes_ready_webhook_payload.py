from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_notes_commit import ReleaseNotesCommit
    from ..models.release_notes_pull_request import ReleaseNotesPullRequest


T = TypeVar("T", bound="ReleaseNotesReadyWebhookPayload")


@_attrs_define
class ReleaseNotesReadyWebhookPayload:
    """A release took over production; its notes. Sent only to webhooks whose events name release.notes.ready. markdown is
    ready for a changelog or a GitHub release.

    """

    app_id: str
    app: str
    deployment_id: str
    commits_known: bool
    total_commits: int
    commits: list[ReleaseNotesCommit]
    pull_requests: list[ReleaseNotesPullRequest]
    authors: list[str]
    changes: str
    markdown: str
    revision: int | Unset = UNSET
    previous_deployment_id: str | Unset = UNSET
    previous_revision: int | Unset = UNSET
    commit: str | Unset = UNSET
    commits_note: str | Unset = UNSET
    """Why the commits are missing."""
    removed_commits: list[ReleaseNotesCommit] | Unset = UNSET
    compare_url: str | Unset = UNSET
    summary: str | Unset = UNSET
    """Written by an AI model, when someone asked for it before the release was announced."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app_id = self.app_id

        app = self.app

        deployment_id = self.deployment_id

        commits_known = self.commits_known

        total_commits = self.total_commits

        commits = []
        for commits_item_data in self.commits:
            commits_item = commits_item_data.to_dict()
            commits.append(commits_item)

        pull_requests = []
        for pull_requests_item_data in self.pull_requests:
            pull_requests_item = pull_requests_item_data.to_dict()
            pull_requests.append(pull_requests_item)

        authors = self.authors

        changes = self.changes

        markdown = self.markdown

        revision = self.revision

        previous_deployment_id = self.previous_deployment_id

        previous_revision = self.previous_revision

        commit = self.commit

        commits_note = self.commits_note

        removed_commits: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.removed_commits, Unset):
            removed_commits = []
            for removed_commits_item_data in self.removed_commits:
                removed_commits_item = removed_commits_item_data.to_dict()
                removed_commits.append(removed_commits_item)

        compare_url = self.compare_url

        summary = self.summary

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app_id": app_id,
                "app": app,
                "deployment_id": deployment_id,
                "commits_known": commits_known,
                "total_commits": total_commits,
                "commits": commits,
                "pull_requests": pull_requests,
                "authors": authors,
                "changes": changes,
                "markdown": markdown,
            }
        )
        if revision is not UNSET:
            field_dict["revision"] = revision
        if previous_deployment_id is not UNSET:
            field_dict["previous_deployment_id"] = previous_deployment_id
        if previous_revision is not UNSET:
            field_dict["previous_revision"] = previous_revision
        if commit is not UNSET:
            field_dict["commit"] = commit
        if commits_note is not UNSET:
            field_dict["commits_note"] = commits_note
        if removed_commits is not UNSET:
            field_dict["removed_commits"] = removed_commits
        if compare_url is not UNSET:
            field_dict["compare_url"] = compare_url
        if summary is not UNSET:
            field_dict["summary"] = summary

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_notes_commit import ReleaseNotesCommit
        from ..models.release_notes_pull_request import ReleaseNotesPullRequest

        d = dict(src_dict)
        app_id = d.pop("app_id")

        app = d.pop("app")

        deployment_id = d.pop("deployment_id")

        commits_known = d.pop("commits_known")

        total_commits = d.pop("total_commits")

        commits = []
        _commits = d.pop("commits")
        for commits_item_data in _commits:
            commits_item = ReleaseNotesCommit.from_dict(commits_item_data)

            commits.append(commits_item)

        pull_requests = []
        _pull_requests = d.pop("pull_requests")
        for pull_requests_item_data in _pull_requests:
            pull_requests_item = ReleaseNotesPullRequest.from_dict(pull_requests_item_data)

            pull_requests.append(pull_requests_item)

        authors = cast(list[str], d.pop("authors"))

        changes = d.pop("changes")

        markdown = d.pop("markdown")

        revision = d.pop("revision", UNSET)

        previous_deployment_id = d.pop("previous_deployment_id", UNSET)

        previous_revision = d.pop("previous_revision", UNSET)

        commit = d.pop("commit", UNSET)

        commits_note = d.pop("commits_note", UNSET)

        _removed_commits = d.pop("removed_commits", UNSET)
        removed_commits: list[ReleaseNotesCommit] | Unset = UNSET
        if _removed_commits is not UNSET:
            removed_commits = []
            for removed_commits_item_data in _removed_commits:
                removed_commits_item = ReleaseNotesCommit.from_dict(removed_commits_item_data)

                removed_commits.append(removed_commits_item)

        compare_url = d.pop("compare_url", UNSET)

        summary = d.pop("summary", UNSET)

        release_notes_ready_webhook_payload = cls(
            app_id=app_id,
            app=app,
            deployment_id=deployment_id,
            commits_known=commits_known,
            total_commits=total_commits,
            commits=commits,
            pull_requests=pull_requests,
            authors=authors,
            changes=changes,
            markdown=markdown,
            revision=revision,
            previous_deployment_id=previous_deployment_id,
            previous_revision=previous_revision,
            commit=commit,
            commits_note=commits_note,
            removed_commits=removed_commits,
            compare_url=compare_url,
            summary=summary,
        )

        release_notes_ready_webhook_payload.additional_properties = d
        return release_notes_ready_webhook_payload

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
