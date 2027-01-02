from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.api_changes_callers_status import APIChangesCallersStatus, check_api_changes_callers_status
from ..models.api_changes_policy import APIChangesPolicy, check_api_changes_policy
from ..models.api_changes_status import APIChangesStatus, check_api_changes_status
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.api_change import APIChange


T = TypeVar("T", bound="APIChanges")


@_attrs_define
class APIChanges:
    """How the API of a deploy differs from the release that was serving."""

    deployment_id: UUID
    status: APIChangesStatus
    changes: list[APIChange]
    total: int
    """Every breaking change, also those not listed."""
    unclassified: int
    """Differences the check could not judge."""
    policy: APIChangesPolicy | Unset = UNSET
    """The app's api_change_check when it was deployed."""
    baseline_deployment_id: UUID | Unset = UNSET
    """The release whose API it was compared with."""
    document: str | Unset = UNSET
    """The OpenAPI file, relative to the source."""
    accepted: bool | Unset = UNSET
    """The deploy was told to go on with its changes."""
    note: str | Unset = UNSET
    """Why the API was not compared."""
    callers_status: APIChangesCallersStatus | Unset = UNSET
    callers_since: datetime.datetime | Unset = UNSET
    """Calls are counted from this time."""
    checked_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = str(self.deployment_id)

        status: str = self.status

        changes = []
        for changes_item_data in self.changes:
            changes_item = changes_item_data.to_dict()
            changes.append(changes_item)

        total = self.total

        unclassified = self.unclassified

        policy: str | Unset = UNSET
        if not isinstance(self.policy, Unset):
            policy = self.policy

        baseline_deployment_id: str | Unset = UNSET
        if not isinstance(self.baseline_deployment_id, Unset):
            baseline_deployment_id = str(self.baseline_deployment_id)

        document = self.document

        accepted = self.accepted

        note = self.note

        callers_status: str | Unset = UNSET
        if not isinstance(self.callers_status, Unset):
            callers_status = self.callers_status

        callers_since: str | Unset = UNSET
        if not isinstance(self.callers_since, Unset):
            callers_since = self.callers_since.isoformat()

        checked_at: str | Unset = UNSET
        if not isinstance(self.checked_at, Unset):
            checked_at = self.checked_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
                "status": status,
                "changes": changes,
                "total": total,
                "unclassified": unclassified,
            }
        )
        if policy is not UNSET:
            field_dict["policy"] = policy
        if baseline_deployment_id is not UNSET:
            field_dict["baseline_deployment_id"] = baseline_deployment_id
        if document is not UNSET:
            field_dict["document"] = document
        if accepted is not UNSET:
            field_dict["accepted"] = accepted
        if note is not UNSET:
            field_dict["note"] = note
        if callers_status is not UNSET:
            field_dict["callers_status"] = callers_status
        if callers_since is not UNSET:
            field_dict["callers_since"] = callers_since
        if checked_at is not UNSET:
            field_dict["checked_at"] = checked_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.api_change import APIChange

        d = dict(src_dict)
        deployment_id = UUID(d.pop("deployment_id"))

        status = check_api_changes_status(d.pop("status"))

        changes = []
        _changes = d.pop("changes")
        for changes_item_data in _changes:
            changes_item = APIChange.from_dict(changes_item_data)

            changes.append(changes_item)

        total = d.pop("total")

        unclassified = d.pop("unclassified")

        _policy = d.pop("policy", UNSET)
        policy: APIChangesPolicy | Unset
        if isinstance(_policy, Unset):
            policy = UNSET
        else:
            policy = check_api_changes_policy(_policy)

        _baseline_deployment_id = d.pop("baseline_deployment_id", UNSET)
        baseline_deployment_id: UUID | Unset
        if isinstance(_baseline_deployment_id, Unset):
            baseline_deployment_id = UNSET
        else:
            baseline_deployment_id = UUID(_baseline_deployment_id)

        document = d.pop("document", UNSET)

        accepted = d.pop("accepted", UNSET)

        note = d.pop("note", UNSET)

        _callers_status = d.pop("callers_status", UNSET)
        callers_status: APIChangesCallersStatus | Unset
        if isinstance(_callers_status, Unset):
            callers_status = UNSET
        else:
            callers_status = check_api_changes_callers_status(_callers_status)

        _callers_since = d.pop("callers_since", UNSET)
        callers_since: datetime.datetime | Unset
        if isinstance(_callers_since, Unset):
            callers_since = UNSET
        else:
            callers_since = datetime.datetime.fromisoformat(_callers_since)

        _checked_at = d.pop("checked_at", UNSET)
        checked_at: datetime.datetime | Unset
        if isinstance(_checked_at, Unset):
            checked_at = UNSET
        else:
            checked_at = datetime.datetime.fromisoformat(_checked_at)

        api_changes = cls(
            deployment_id=deployment_id,
            status=status,
            changes=changes,
            total=total,
            unclassified=unclassified,
            policy=policy,
            baseline_deployment_id=baseline_deployment_id,
            document=document,
            accepted=accepted,
            note=note,
            callers_status=callers_status,
            callers_since=callers_since,
            checked_at=checked_at,
        )

        api_changes.additional_properties = d
        return api_changes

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
