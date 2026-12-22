from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ManagedPostgresRestoreDrillScheduleVerification")


@_attrs_define
class ManagedPostgresRestoreDrillScheduleVerification:
    """Follow-up commands after changing a schedule with replacement checks."""

    run_now_command_args: list[str]
    """Runs the revision created by the update."""
    strict_check_command_args_template: list[str]
    """Replace the MAX_AGE placeholder with the freshness limit."""
    pinned_check_command_args_template: list[str] | Unset = UNSET
    """Checks the revision created by the update. Replace the MAX_AGE placeholder with the freshness limit."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        run_now_command_args = self.run_now_command_args

        strict_check_command_args_template = self.strict_check_command_args_template

        pinned_check_command_args_template: list[str] | Unset = UNSET
        if not isinstance(self.pinned_check_command_args_template, Unset):
            pinned_check_command_args_template = self.pinned_check_command_args_template

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "run_now_command_args": run_now_command_args,
                "strict_check_command_args_template": strict_check_command_args_template,
            }
        )
        if pinned_check_command_args_template is not UNSET:
            field_dict["pinned_check_command_args_template"] = pinned_check_command_args_template

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        run_now_command_args = cast(list[str], d.pop("run_now_command_args"))

        strict_check_command_args_template = cast(list[str], d.pop("strict_check_command_args_template"))

        pinned_check_command_args_template = cast(list[str], d.pop("pinned_check_command_args_template", UNSET))

        managed_postgres_restore_drill_schedule_verification = cls(
            run_now_command_args=run_now_command_args,
            strict_check_command_args_template=strict_check_command_args_template,
            pinned_check_command_args_template=pinned_check_command_args_template,
        )

        managed_postgres_restore_drill_schedule_verification.additional_properties = d
        return managed_postgres_restore_drill_schedule_verification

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
