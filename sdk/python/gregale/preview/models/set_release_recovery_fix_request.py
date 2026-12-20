from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.set_release_recovery_fix_request_validation_window_days import (
    SetReleaseRecoveryFixRequestValidationWindowDays,
    check_set_release_recovery_fix_request_validation_window_days,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_recovery_validation_target import ReleaseRecoveryValidationTarget


T = TypeVar("T", bound="SetReleaseRecoveryFixRequest")


@_attrs_define
class SetReleaseRecoveryFixRequest:
    """Set release recovery fix request."""

    activation_id: UUID
    """Activation after the reviewed release in the same environment."""
    validation_window_days: SetReleaseRecoveryFixRequestValidationWindowDays | Unset = UNSET
    """Full entry days per period. Omit to preserve the selection or use one day for a new fix."""
    validation_target: None | ReleaseRecoveryValidationTarget | Unset = UNSET
    """Success target for this activation. Omit to preserve it or use null to remove it before validation is saved."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from ..models.release_recovery_validation_target import ReleaseRecoveryValidationTarget

        activation_id = str(self.activation_id)

        validation_window_days: int | Unset = UNSET
        if not isinstance(self.validation_window_days, Unset):
            validation_window_days = self.validation_window_days

        validation_target: dict[str, Any] | None | Unset
        if isinstance(self.validation_target, Unset):
            validation_target = UNSET
        elif isinstance(self.validation_target, ReleaseRecoveryValidationTarget):
            validation_target = self.validation_target.to_dict()
        else:
            validation_target = self.validation_target

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "activation_id": activation_id,
            }
        )
        if validation_window_days is not UNSET:
            field_dict["validation_window_days"] = validation_window_days
        if validation_target is not UNSET:
            field_dict["validation_target"] = validation_target

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_recovery_validation_target import ReleaseRecoveryValidationTarget

        d = dict(src_dict)
        activation_id = UUID(d.pop("activation_id"))

        _validation_window_days = d.pop("validation_window_days", UNSET)
        validation_window_days: SetReleaseRecoveryFixRequestValidationWindowDays | Unset
        if isinstance(_validation_window_days, Unset):
            validation_window_days = UNSET
        else:
            validation_window_days = check_set_release_recovery_fix_request_validation_window_days(
                _validation_window_days
            )

        def _parse_validation_target(data: object) -> None | ReleaseRecoveryValidationTarget | Unset:
            if data is None:
                return data
            if isinstance(data, Unset):
                return data
            try:
                if not isinstance(data, dict):
                    raise TypeError()
                validation_target_type_0 = ReleaseRecoveryValidationTarget.from_dict(data)

                return validation_target_type_0
            except (TypeError, ValueError, AttributeError, KeyError):
                pass
            return cast(None | ReleaseRecoveryValidationTarget | Unset, data)

        validation_target = _parse_validation_target(d.pop("validation_target", UNSET))

        set_release_recovery_fix_request = cls(
            activation_id=activation_id,
            validation_window_days=validation_window_days,
            validation_target=validation_target,
        )

        set_release_recovery_fix_request.additional_properties = d
        return set_release_recovery_fix_request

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
