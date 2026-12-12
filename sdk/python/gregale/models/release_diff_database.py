from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_diff_database_run import ReleaseDiffDatabaseRun


T = TypeVar("T", bound="ReleaseDiffDatabase")


@_attrs_define
class ReleaseDiffDatabase:
    """The releases' command comparison and outcome evidence for the commands that normally run database migrations."""

    changed: bool
    """Whether the release command text changed."""
    from_release_command: str | Unset = UNSET
    to_release_command: str | Unset = UNSET
    from_run: ReleaseDiffDatabaseRun | Unset = UNSET
    """Evidence about one release command task, independent of its command text."""
    to_run: ReleaseDiffDatabaseRun | Unset = UNSET
    """Evidence about one release command task, independent of its command text."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        changed = self.changed

        from_release_command = self.from_release_command

        to_release_command = self.to_release_command

        from_run: dict[str, Any] | Unset = UNSET
        if not isinstance(self.from_run, Unset):
            from_run = self.from_run.to_dict()

        to_run: dict[str, Any] | Unset = UNSET
        if not isinstance(self.to_run, Unset):
            to_run = self.to_run.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "changed": changed,
            }
        )
        if from_release_command is not UNSET:
            field_dict["from_release_command"] = from_release_command
        if to_release_command is not UNSET:
            field_dict["to_release_command"] = to_release_command
        if from_run is not UNSET:
            field_dict["from_run"] = from_run
        if to_run is not UNSET:
            field_dict["to_run"] = to_run

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_database_run import ReleaseDiffDatabaseRun

        d = dict(src_dict)
        changed = d.pop("changed")

        from_release_command = d.pop("from_release_command", UNSET)

        to_release_command = d.pop("to_release_command", UNSET)

        _from_run = d.pop("from_run", UNSET)
        from_run: ReleaseDiffDatabaseRun | Unset
        if isinstance(_from_run, Unset):
            from_run = UNSET
        else:
            from_run = ReleaseDiffDatabaseRun.from_dict(_from_run)

        _to_run = d.pop("to_run", UNSET)
        to_run: ReleaseDiffDatabaseRun | Unset
        if isinstance(_to_run, Unset):
            to_run = UNSET
        else:
            to_run = ReleaseDiffDatabaseRun.from_dict(_to_run)

        release_diff_database = cls(
            changed=changed,
            from_release_command=from_release_command,
            to_release_command=to_release_command,
            from_run=from_run,
            to_run=to_run,
        )

        release_diff_database.additional_properties = d
        return release_diff_database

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
