from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_recovery_validation_setup_window_days import (
    ReleaseRecoveryValidationSetupWindowDays,
    check_release_recovery_validation_setup_window_days,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_recovery_validation_option import ReleaseRecoveryValidationOption
    from ..models.release_recovery_validation_target import ReleaseRecoveryValidationTarget


T = TypeVar("T", bound="ReleaseRecoveryValidationSetup")


@_attrs_define
class ReleaseRecoveryValidationSetup:
    """Release recovery validation setup."""

    window_days: ReleaseRecoveryValidationSetupWindowDays
    """Selected window for this activation or one day by default."""
    locked: bool
    """A saved comparison locks the window and target for this activation."""
    options: list[ReleaseRecoveryValidationOption]
    target: ReleaseRecoveryValidationTarget | Unset = UNSET
    """Release recovery validation target."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        window_days: int = self.window_days

        locked = self.locked

        options = []
        for options_item_data in self.options:
            options_item = options_item_data.to_dict()
            options.append(options_item)

        target: dict[str, Any] | Unset = UNSET
        if not isinstance(self.target, Unset):
            target = self.target.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "window_days": window_days,
                "locked": locked,
                "options": options,
            }
        )
        if target is not UNSET:
            field_dict["target"] = target

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_recovery_validation_option import ReleaseRecoveryValidationOption
        from ..models.release_recovery_validation_target import ReleaseRecoveryValidationTarget

        d = dict(src_dict)
        window_days = check_release_recovery_validation_setup_window_days(d.pop("window_days"))

        locked = d.pop("locked")

        options = []
        _options = d.pop("options")
        for options_item_data in _options:
            options_item = ReleaseRecoveryValidationOption.from_dict(options_item_data)

            options.append(options_item)

        _target = d.pop("target", UNSET)
        target: ReleaseRecoveryValidationTarget | Unset
        if isinstance(_target, Unset):
            target = UNSET
        else:
            target = ReleaseRecoveryValidationTarget.from_dict(_target)

        release_recovery_validation_setup = cls(
            window_days=window_days,
            locked=locked,
            options=options,
            target=target,
        )

        release_recovery_validation_setup.additional_properties = d
        return release_recovery_validation_setup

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
