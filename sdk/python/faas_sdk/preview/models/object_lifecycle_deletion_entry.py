from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define

from ..models.object_lifecycle_deletion_entry_effect import (
    ObjectLifecycleDeletionEntryEffect,
    check_object_lifecycle_deletion_entry_effect,
)
from ..models.object_lifecycle_deletion_entry_outcome import (
    ObjectLifecycleDeletionEntryOutcome,
    check_object_lifecycle_deletion_entry_outcome,
)
from ..models.object_lifecycle_deletion_entry_reason import (
    ObjectLifecycleDeletionEntryReason,
    check_object_lifecycle_deletion_entry_reason,
)
from ..models.object_lifecycle_deletion_entry_rule_kind import (
    ObjectLifecycleDeletionEntryRuleKind,
    check_object_lifecycle_deletion_entry_rule_kind,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.object_lifecycle_protection_deferral import ObjectLifecycleProtectionDeferral


T = TypeVar("T", bound="ObjectLifecycleDeletionEntry")


@_attrs_define
class ObjectLifecycleDeletionEntry:
    """Recorded lifecycle attempt with a customer-facing key and rule identity."""

    id: UUID
    key: str
    rule_id: str
    rule_kind: ObjectLifecycleDeletionEntryRuleKind
    outcome: ObjectLifecycleDeletionEntryOutcome
    verified: bool
    """ The receipt records exact-version absence proof. """
    updated_at: datetime.datetime
    version_id: str | Unset = UNSET
    """ Gregale version selector for an exact target when available. """
    effect: ObjectLifecycleDeletionEntryEffect | Unset = UNSET
    """ Recorded effect of a completed attempt. """
    reason: ObjectLifecycleDeletionEntryReason | Unset = UNSET
    protection_deferral: ObjectLifecycleProtectionDeferral | Unset = UNSET
    """ Protection observed for the exact version when cleanup deferred a deletion. """

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        key = self.key

        rule_id = self.rule_id

        rule_kind: str = self.rule_kind

        outcome: str = self.outcome

        verified = self.verified

        updated_at = self.updated_at.isoformat()

        version_id = self.version_id

        effect: str | Unset = UNSET
        if not isinstance(self.effect, Unset):
            effect = self.effect

        reason: str | Unset = UNSET
        if not isinstance(self.reason, Unset):
            reason = self.reason

        protection_deferral: dict[str, Any] | Unset = UNSET
        if not isinstance(self.protection_deferral, Unset):
            protection_deferral = self.protection_deferral.to_dict()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "id": id,
                "key": key,
                "rule_id": rule_id,
                "rule_kind": rule_kind,
                "outcome": outcome,
                "verified": verified,
                "updated_at": updated_at,
            }
        )
        if version_id is not UNSET:
            field_dict["version_id"] = version_id
        if effect is not UNSET:
            field_dict["effect"] = effect
        if reason is not UNSET:
            field_dict["reason"] = reason
        if protection_deferral is not UNSET:
            field_dict["protection_deferral"] = protection_deferral

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.object_lifecycle_protection_deferral import ObjectLifecycleProtectionDeferral

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        key = d.pop("key")

        rule_id = d.pop("rule_id")

        rule_kind = check_object_lifecycle_deletion_entry_rule_kind(d.pop("rule_kind"))

        outcome = check_object_lifecycle_deletion_entry_outcome(d.pop("outcome"))

        verified = d.pop("verified")

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        version_id = d.pop("version_id", UNSET)

        _effect = d.pop("effect", UNSET)
        effect: ObjectLifecycleDeletionEntryEffect | Unset
        if isinstance(_effect, Unset):
            effect = UNSET
        else:
            effect = check_object_lifecycle_deletion_entry_effect(_effect)

        _reason = d.pop("reason", UNSET)
        reason: ObjectLifecycleDeletionEntryReason | Unset
        if isinstance(_reason, Unset):
            reason = UNSET
        else:
            reason = check_object_lifecycle_deletion_entry_reason(_reason)

        _protection_deferral = d.pop("protection_deferral", UNSET)
        protection_deferral: ObjectLifecycleProtectionDeferral | Unset
        if isinstance(_protection_deferral, Unset):
            protection_deferral = UNSET
        else:
            protection_deferral = ObjectLifecycleProtectionDeferral.from_dict(_protection_deferral)

        object_lifecycle_deletion_entry = cls(
            id=id,
            key=key,
            rule_id=rule_id,
            rule_kind=rule_kind,
            outcome=outcome,
            verified=verified,
            updated_at=updated_at,
            version_id=version_id,
            effect=effect,
            reason=reason,
            protection_deferral=protection_deferral,
        )

        return object_lifecycle_deletion_entry
