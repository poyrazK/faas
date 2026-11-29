from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.canary_cache_preparation_policy import CanaryCachePreparationPolicy, check_canary_cache_preparation_policy
from ..models.canary_cache_preparation_recovery_action import (
    CanaryCachePreparationRecoveryAction,
    check_canary_cache_preparation_recovery_action,
)
from ..models.canary_cache_preparation_state import CanaryCachePreparationState, check_canary_cache_preparation_state
from ..types import UNSET, Unset

T = TypeVar("T", bound="CanaryCachePreparation")


@_attrs_define
class CanaryCachePreparation:
    """Preparation and outcome for the final canary promotion."""

    state: CanaryCachePreparationState
    policy: CanaryCachePreparationPolicy
    requested_at: datetime.datetime
    detail: str | Unset = UNSET
    checks_passed_at: datetime.datetime | Unset = UNSET
    """ When the final rollout checks first passed for this cache plan. """
    prestaged: bool | Unset = UNSET
    """ Preparation started during the final canary stage. """
    ready_at: datetime.datetime | Unset = UNSET
    cutover_at: datetime.datetime | Unset = UNSET
    fresh_until: datetime.datetime | Unset = UNSET
    hold_id: UUID | Unset = UNSET
    """ The exact failed preparation that can accept a recovery choice. """
    held_at: datetime.datetime | Unset = UNSET
    recovery_action: CanaryCachePreparationRecoveryAction | Unset = UNSET
    recovery_at: datetime.datetime | Unset = UNSET
    recovery_actor: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        state: str = self.state

        policy: str = self.policy

        requested_at = self.requested_at.isoformat()

        detail = self.detail

        checks_passed_at: str | Unset = UNSET
        if not isinstance(self.checks_passed_at, Unset):
            checks_passed_at = self.checks_passed_at.isoformat()

        prestaged = self.prestaged

        ready_at: str | Unset = UNSET
        if not isinstance(self.ready_at, Unset):
            ready_at = self.ready_at.isoformat()

        cutover_at: str | Unset = UNSET
        if not isinstance(self.cutover_at, Unset):
            cutover_at = self.cutover_at.isoformat()

        fresh_until: str | Unset = UNSET
        if not isinstance(self.fresh_until, Unset):
            fresh_until = self.fresh_until.isoformat()

        hold_id: str | Unset = UNSET
        if not isinstance(self.hold_id, Unset):
            hold_id = str(self.hold_id)

        held_at: str | Unset = UNSET
        if not isinstance(self.held_at, Unset):
            held_at = self.held_at.isoformat()

        recovery_action: str | Unset = UNSET
        if not isinstance(self.recovery_action, Unset):
            recovery_action = self.recovery_action

        recovery_at: str | Unset = UNSET
        if not isinstance(self.recovery_at, Unset):
            recovery_at = self.recovery_at.isoformat()

        recovery_actor = self.recovery_actor

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "state": state,
                "policy": policy,
                "requested_at": requested_at,
            }
        )
        if detail is not UNSET:
            field_dict["detail"] = detail
        if checks_passed_at is not UNSET:
            field_dict["checks_passed_at"] = checks_passed_at
        if prestaged is not UNSET:
            field_dict["prestaged"] = prestaged
        if ready_at is not UNSET:
            field_dict["ready_at"] = ready_at
        if cutover_at is not UNSET:
            field_dict["cutover_at"] = cutover_at
        if fresh_until is not UNSET:
            field_dict["fresh_until"] = fresh_until
        if hold_id is not UNSET:
            field_dict["hold_id"] = hold_id
        if held_at is not UNSET:
            field_dict["held_at"] = held_at
        if recovery_action is not UNSET:
            field_dict["recovery_action"] = recovery_action
        if recovery_at is not UNSET:
            field_dict["recovery_at"] = recovery_at
        if recovery_actor is not UNSET:
            field_dict["recovery_actor"] = recovery_actor

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        state = check_canary_cache_preparation_state(d.pop("state"))

        policy = check_canary_cache_preparation_policy(d.pop("policy"))

        requested_at = datetime.datetime.fromisoformat(d.pop("requested_at"))

        detail = d.pop("detail", UNSET)

        _checks_passed_at = d.pop("checks_passed_at", UNSET)
        checks_passed_at: datetime.datetime | Unset
        if isinstance(_checks_passed_at, Unset):
            checks_passed_at = UNSET
        else:
            checks_passed_at = datetime.datetime.fromisoformat(_checks_passed_at)

        prestaged = d.pop("prestaged", UNSET)

        _ready_at = d.pop("ready_at", UNSET)
        ready_at: datetime.datetime | Unset
        if isinstance(_ready_at, Unset):
            ready_at = UNSET
        else:
            ready_at = datetime.datetime.fromisoformat(_ready_at)

        _cutover_at = d.pop("cutover_at", UNSET)
        cutover_at: datetime.datetime | Unset
        if isinstance(_cutover_at, Unset):
            cutover_at = UNSET
        else:
            cutover_at = datetime.datetime.fromisoformat(_cutover_at)

        _fresh_until = d.pop("fresh_until", UNSET)
        fresh_until: datetime.datetime | Unset
        if isinstance(_fresh_until, Unset):
            fresh_until = UNSET
        else:
            fresh_until = datetime.datetime.fromisoformat(_fresh_until)

        _hold_id = d.pop("hold_id", UNSET)
        hold_id: UUID | Unset
        if isinstance(_hold_id, Unset):
            hold_id = UNSET
        else:
            hold_id = UUID(_hold_id)

        _held_at = d.pop("held_at", UNSET)
        held_at: datetime.datetime | Unset
        if isinstance(_held_at, Unset):
            held_at = UNSET
        else:
            held_at = datetime.datetime.fromisoformat(_held_at)

        _recovery_action = d.pop("recovery_action", UNSET)
        recovery_action: CanaryCachePreparationRecoveryAction | Unset
        if isinstance(_recovery_action, Unset):
            recovery_action = UNSET
        else:
            recovery_action = check_canary_cache_preparation_recovery_action(_recovery_action)

        _recovery_at = d.pop("recovery_at", UNSET)
        recovery_at: datetime.datetime | Unset
        if isinstance(_recovery_at, Unset):
            recovery_at = UNSET
        else:
            recovery_at = datetime.datetime.fromisoformat(_recovery_at)

        recovery_actor = d.pop("recovery_actor", UNSET)

        canary_cache_preparation = cls(
            state=state,
            policy=policy,
            requested_at=requested_at,
            detail=detail,
            checks_passed_at=checks_passed_at,
            prestaged=prestaged,
            ready_at=ready_at,
            cutover_at=cutover_at,
            fresh_until=fresh_until,
            hold_id=hold_id,
            held_at=held_at,
            recovery_action=recovery_action,
            recovery_at=recovery_at,
            recovery_actor=recovery_actor,
        )

        canary_cache_preparation.additional_properties = d
        return canary_cache_preparation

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
