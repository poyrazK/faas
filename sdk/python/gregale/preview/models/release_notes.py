from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_diff import ReleaseDiff
    from ..models.release_notes_commit import ReleaseNotesCommit
    from ..models.release_notes_pull_request import ReleaseNotesPullRequest
    from ..models.release_notes_summary import ReleaseNotesSummary


T = TypeVar("T", bound="ReleaseNotes")


@_attrs_define
class ReleaseNotes:
    """What a release brought since the release before it."""

    app: str
    commits: list[ReleaseNotesCommit]
    total_commits: int
    """Every new commit, including those not listed."""
    pull_requests: list[ReleaseNotesPullRequest]
    authors: list[str]
    commits_known: bool
    changes: ReleaseDiff
    """What changed between two releases of one app."""
    removed_commits: list[ReleaseNotesCommit] | Unset = UNSET
    """Commits the earlier release had and this one does not."""
    commits_note: str | Unset = UNSET
    """Why the commits are not listed."""
    summary: ReleaseNotesSummary | Unset = UNSET
    """A short text an AI model wrote from the commit subjects."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        commits = []
        for commits_item_data in self.commits:
            commits_item = commits_item_data.to_dict()
            commits.append(commits_item)

        total_commits = self.total_commits

        pull_requests = []
        for pull_requests_item_data in self.pull_requests:
            pull_requests_item = pull_requests_item_data.to_dict()
            pull_requests.append(pull_requests_item)

        authors = self.authors

        commits_known = self.commits_known

        changes = self.changes.to_dict()

        removed_commits: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.removed_commits, Unset):
            removed_commits = []
            for removed_commits_item_data in self.removed_commits:
                removed_commits_item = removed_commits_item_data.to_dict()
                removed_commits.append(removed_commits_item)

        commits_note = self.commits_note

        summary: dict[str, Any] | Unset = UNSET
        if not isinstance(self.summary, Unset):
            summary = self.summary.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "commits": commits,
                "total_commits": total_commits,
                "pull_requests": pull_requests,
                "authors": authors,
                "commits_known": commits_known,
                "changes": changes,
            }
        )
        if removed_commits is not UNSET:
            field_dict["removed_commits"] = removed_commits
        if commits_note is not UNSET:
            field_dict["commits_note"] = commits_note
        if summary is not UNSET:
            field_dict["summary"] = summary

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff import ReleaseDiff
        from ..models.release_notes_commit import ReleaseNotesCommit
        from ..models.release_notes_pull_request import ReleaseNotesPullRequest
        from ..models.release_notes_summary import ReleaseNotesSummary

        d = dict(src_dict)
        app = d.pop("app")

        commits = []
        _commits = d.pop("commits")
        for commits_item_data in _commits:
            commits_item = ReleaseNotesCommit.from_dict(commits_item_data)

            commits.append(commits_item)

        total_commits = d.pop("total_commits")

        pull_requests = []
        _pull_requests = d.pop("pull_requests")
        for pull_requests_item_data in _pull_requests:
            pull_requests_item = ReleaseNotesPullRequest.from_dict(pull_requests_item_data)

            pull_requests.append(pull_requests_item)

        authors = cast(list[str], d.pop("authors"))

        commits_known = d.pop("commits_known")

        changes = ReleaseDiff.from_dict(d.pop("changes"))

        _removed_commits = d.pop("removed_commits", UNSET)
        removed_commits: list[ReleaseNotesCommit] | Unset = UNSET
        if _removed_commits is not UNSET:
            removed_commits = []
            for removed_commits_item_data in _removed_commits:
                removed_commits_item = ReleaseNotesCommit.from_dict(removed_commits_item_data)

                removed_commits.append(removed_commits_item)

        commits_note = d.pop("commits_note", UNSET)

        _summary = d.pop("summary", UNSET)
        summary: ReleaseNotesSummary | Unset
        if isinstance(_summary, Unset):
            summary = UNSET
        else:
            summary = ReleaseNotesSummary.from_dict(_summary)

        release_notes = cls(
            app=app,
            commits=commits,
            total_commits=total_commits,
            pull_requests=pull_requests,
            authors=authors,
            commits_known=commits_known,
            changes=changes,
            removed_commits=removed_commits,
            commits_note=commits_note,
            summary=summary,
        )

        release_notes.additional_properties = d
        return release_notes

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
