from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.managed_postgres_backup_verification import ManagedPostgresBackupVerification
    from ..models.managed_postgres_recovery_action import ManagedPostgresRecoveryAction
    from ..models.project_promotion_recovery_binding import ProjectPromotionRecoveryBinding


T = TypeVar("T", bound="ProjectPromotionBackupReceiptDatabase")


@_attrs_define
class ProjectPromotionBackupReceiptDatabase:
    """A database and the verification pinned in a PostgreSQL promotion receipt."""

    verification: ManagedPostgresBackupVerification
    """A receipt for one scheduled backup. A passing receipt includes confirmed target cleanup."""
    bindings: list[ProjectPromotionRecoveryBinding]
    action: ManagedPostgresRecoveryAction | Unset = UNSET
    """Read-only CLI follow-up scoped to the database and organization."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        verification = self.verification.to_dict()

        bindings = []
        for bindings_item_data in self.bindings:
            bindings_item = bindings_item_data.to_dict()
            bindings.append(bindings_item)

        action: dict[str, Any] | Unset = UNSET
        if not isinstance(self.action, Unset):
            action = self.action.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "verification": verification,
                "bindings": bindings,
            }
        )
        if action is not UNSET:
            field_dict["action"] = action

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.managed_postgres_backup_verification import ManagedPostgresBackupVerification
        from ..models.managed_postgres_recovery_action import ManagedPostgresRecoveryAction
        from ..models.project_promotion_recovery_binding import ProjectPromotionRecoveryBinding

        d = dict(src_dict)
        verification = ManagedPostgresBackupVerification.from_dict(d.pop("verification"))

        bindings = []
        _bindings = d.pop("bindings")
        for bindings_item_data in _bindings:
            bindings_item = ProjectPromotionRecoveryBinding.from_dict(bindings_item_data)

            bindings.append(bindings_item)

        _action = d.pop("action", UNSET)
        action: ManagedPostgresRecoveryAction | Unset
        if isinstance(_action, Unset):
            action = UNSET
        else:
            action = ManagedPostgresRecoveryAction.from_dict(_action)

        project_promotion_backup_receipt_database = cls(
            verification=verification,
            bindings=bindings,
            action=action,
        )

        project_promotion_backup_receipt_database.additional_properties = d
        return project_promotion_backup_receipt_database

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
