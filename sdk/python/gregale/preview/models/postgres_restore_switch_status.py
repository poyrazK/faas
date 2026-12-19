from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.database_switch import DatabaseSwitch
    from ..models.postgres_restore_switch_check import PostgresRestoreSwitchCheck
    from ..models.postgres_restore_switch_verification import PostgresRestoreSwitchVerification


T = TypeVar("T", bound="PostgresRestoreSwitchStatus")


@_attrs_define
class PostgresRestoreSwitchStatus:
    """Current switch state and its last recorded verification outcomes."""

    app: str
    switch: DatabaseSwitch
    """A rollback that restores the app's managed PostgreSQL database with the code. The database is restored to
    restore_point as a new database, and the app moves to it and to the target release while it is fenced."""
    latest_attempt: PostgresRestoreSwitchVerification | Unset = UNSET
    """The restore switch phase and independent live application verification."""
    last_pass: PostgresRestoreSwitchVerification | Unset = UNSET
    """The restore switch phase and independent live application verification."""
    check: PostgresRestoreSwitchCheck | Unset = UNSET
    """Freshness verdict for the latest recorded application verification probe."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        switch = self.switch.to_dict()

        latest_attempt: dict[str, Any] | Unset = UNSET
        if not isinstance(self.latest_attempt, Unset):
            latest_attempt = self.latest_attempt.to_dict()

        last_pass: dict[str, Any] | Unset = UNSET
        if not isinstance(self.last_pass, Unset):
            last_pass = self.last_pass.to_dict()

        check: dict[str, Any] | Unset = UNSET
        if not isinstance(self.check, Unset):
            check = self.check.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "switch": switch,
            }
        )
        if latest_attempt is not UNSET:
            field_dict["latest_attempt"] = latest_attempt
        if last_pass is not UNSET:
            field_dict["last_pass"] = last_pass
        if check is not UNSET:
            field_dict["check"] = check

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.database_switch import DatabaseSwitch
        from ..models.postgres_restore_switch_check import PostgresRestoreSwitchCheck
        from ..models.postgres_restore_switch_verification import PostgresRestoreSwitchVerification

        d = dict(src_dict)
        app = d.pop("app")

        switch = DatabaseSwitch.from_dict(d.pop("switch"))

        _latest_attempt = d.pop("latest_attempt", UNSET)
        latest_attempt: PostgresRestoreSwitchVerification | Unset
        if isinstance(_latest_attempt, Unset):
            latest_attempt = UNSET
        else:
            latest_attempt = PostgresRestoreSwitchVerification.from_dict(_latest_attempt)

        _last_pass = d.pop("last_pass", UNSET)
        last_pass: PostgresRestoreSwitchVerification | Unset
        if isinstance(_last_pass, Unset):
            last_pass = UNSET
        else:
            last_pass = PostgresRestoreSwitchVerification.from_dict(_last_pass)

        _check = d.pop("check", UNSET)
        check: PostgresRestoreSwitchCheck | Unset
        if isinstance(_check, Unset):
            check = UNSET
        else:
            check = PostgresRestoreSwitchCheck.from_dict(_check)

        postgres_restore_switch_status = cls(
            app=app,
            switch=switch,
            latest_attempt=latest_attempt,
            last_pass=last_pass,
            check=check,
        )

        postgres_restore_switch_status.additional_properties = d
        return postgres_restore_switch_status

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
