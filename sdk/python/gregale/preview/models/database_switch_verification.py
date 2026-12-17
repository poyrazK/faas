from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.database_switch_health_policy import DatabaseSwitchHealthPolicy
    from ..models.database_switch_verification_run import DatabaseSwitchVerificationRun


T = TypeVar("T", bound="DatabaseSwitchVerification")


@_attrs_define
class DatabaseSwitchVerification:
    """The captured verification policy, current attempt, and bounded history of prior attempts."""

    policy: DatabaseSwitchHealthPolicy
    """Health criteria fixed at the start of a coordinated rollback. Omit the policy to use the defaults."""
    current: DatabaseSwitchVerificationRun | Unset = UNSET
    """A production verification attempt with its outcome, observation window, and latest probe results."""
    history: list[DatabaseSwitchVerificationRun] | Unset = UNSET
    """Original failed verification and up to four prior rechecks, oldest first."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        policy = self.policy.to_dict()

        current: dict[str, Any] | Unset = UNSET
        if not isinstance(self.current, Unset):
            current = self.current.to_dict()

        history: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.history, Unset):
            history = []
            for history_item_data in self.history:
                history_item = history_item_data.to_dict()
                history.append(history_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "policy": policy,
            }
        )
        if current is not UNSET:
            field_dict["current"] = current
        if history is not UNSET:
            field_dict["history"] = history

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.database_switch_health_policy import DatabaseSwitchHealthPolicy
        from ..models.database_switch_verification_run import DatabaseSwitchVerificationRun

        d = dict(src_dict)
        policy = DatabaseSwitchHealthPolicy.from_dict(d.pop("policy"))

        _current = d.pop("current", UNSET)
        current: DatabaseSwitchVerificationRun | Unset
        if isinstance(_current, Unset):
            current = UNSET
        else:
            current = DatabaseSwitchVerificationRun.from_dict(_current)

        _history = d.pop("history", UNSET)
        history: list[DatabaseSwitchVerificationRun] | Unset = UNSET
        if _history is not UNSET:
            history = []
            for history_item_data in _history:
                history_item = DatabaseSwitchVerificationRun.from_dict(history_item_data)

                history.append(history_item)

        database_switch_verification = cls(
            policy=policy,
            current=current,
            history=history,
        )

        database_switch_verification.additional_properties = d
        return database_switch_verification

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
