from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_migration_pull_request_status import (
    PostgresMigrationPullRequestStatus,
    check_postgres_migration_pull_request_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_migration_rehearsal import PostgresMigrationRehearsal


T = TypeVar("T", bound="PostgresMigrationPullRequest")


@_attrs_define
class PostgresMigrationPullRequest:
    """Live commit-pair projection for one app's tracked GitHub pull request."""

    app: str
    """Slug of the app that tracks this pull request."""
    pr: int
    status: PostgresMigrationPullRequestStatus
    base_sha: str | Unset = UNSET
    """Current base branch commit when verified."""
    head_sha: str | Unset = UNSET
    """Current candidate commit when verified."""
    code: str | Unset = UNSET
    run: PostgresMigrationRehearsal | Unset = UNSET
    """Sanitized managed rehearsal evidence with exact commit identities and temporary database cleanup state."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        pr = self.pr

        status: str = self.status

        base_sha = self.base_sha

        head_sha = self.head_sha

        code = self.code

        run: dict[str, Any] | Unset = UNSET
        if not isinstance(self.run, Unset):
            run = self.run.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "pr": pr,
                "status": status,
            }
        )
        if base_sha is not UNSET:
            field_dict["base_sha"] = base_sha
        if head_sha is not UNSET:
            field_dict["head_sha"] = head_sha
        if code is not UNSET:
            field_dict["code"] = code
        if run is not UNSET:
            field_dict["run"] = run

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_migration_rehearsal import PostgresMigrationRehearsal

        d = dict(src_dict)
        app = d.pop("app")

        pr = d.pop("pr")

        status = check_postgres_migration_pull_request_status(d.pop("status"))

        base_sha = d.pop("base_sha", UNSET)

        head_sha = d.pop("head_sha", UNSET)

        code = d.pop("code", UNSET)

        _run = d.pop("run", UNSET)
        run: PostgresMigrationRehearsal | Unset
        if isinstance(_run, Unset):
            run = UNSET
        else:
            run = PostgresMigrationRehearsal.from_dict(_run)

        postgres_migration_pull_request = cls(
            app=app,
            pr=pr,
            status=status,
            base_sha=base_sha,
            head_sha=head_sha,
            code=code,
            run=run,
        )

        postgres_migration_pull_request.additional_properties = d
        return postgres_migration_pull_request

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
