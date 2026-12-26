from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="DeploymentTrafficChange")


@_attrs_define
class DeploymentTrafficChange:
    """The moment one deployment of an app took all of the environment's traffic from a different deployment."""

    id: UUID
    app: str
    """Slug of the deployed app."""
    deployment_id: UUID
    previous_deployment_id: UUID
    started_at: datetime.datetime
    """When the deployment got all the traffic."""
    revision: int | Unset = UNSET
    """Absent once the deployment is deleted."""
    previous_revision: int | Unset = UNSET
    """Absent once the previous deployment is deleted."""
    rollout_started_at: datetime.datetime | Unset = UNSET
    """When a canary began; both versions served from then until started_at."""
    ended_at: datetime.datetime | Unset = UNSET
    """When it stopped getting all the traffic."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        app = self.app

        deployment_id = str(self.deployment_id)

        previous_deployment_id = str(self.previous_deployment_id)

        started_at = self.started_at.isoformat()

        revision = self.revision

        previous_revision = self.previous_revision

        rollout_started_at: str | Unset = UNSET
        if not isinstance(self.rollout_started_at, Unset):
            rollout_started_at = self.rollout_started_at.isoformat()

        ended_at: str | Unset = UNSET
        if not isinstance(self.ended_at, Unset):
            ended_at = self.ended_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "app": app,
                "deployment_id": deployment_id,
                "previous_deployment_id": previous_deployment_id,
                "started_at": started_at,
            }
        )
        if revision is not UNSET:
            field_dict["revision"] = revision
        if previous_revision is not UNSET:
            field_dict["previous_revision"] = previous_revision
        if rollout_started_at is not UNSET:
            field_dict["rollout_started_at"] = rollout_started_at
        if ended_at is not UNSET:
            field_dict["ended_at"] = ended_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        app = d.pop("app")

        deployment_id = UUID(d.pop("deployment_id"))

        previous_deployment_id = UUID(d.pop("previous_deployment_id"))

        started_at = datetime.datetime.fromisoformat(d.pop("started_at"))

        revision = d.pop("revision", UNSET)

        previous_revision = d.pop("previous_revision", UNSET)

        _rollout_started_at = d.pop("rollout_started_at", UNSET)
        rollout_started_at: datetime.datetime | Unset
        if isinstance(_rollout_started_at, Unset):
            rollout_started_at = UNSET
        else:
            rollout_started_at = datetime.datetime.fromisoformat(_rollout_started_at)

        _ended_at = d.pop("ended_at", UNSET)
        ended_at: datetime.datetime | Unset
        if isinstance(_ended_at, Unset):
            ended_at = UNSET
        else:
            ended_at = datetime.datetime.fromisoformat(_ended_at)

        deployment_traffic_change = cls(
            id=id,
            app=app,
            deployment_id=deployment_id,
            previous_deployment_id=previous_deployment_id,
            started_at=started_at,
            revision=revision,
            previous_revision=previous_revision,
            rollout_started_at=rollout_started_at,
            ended_at=ended_at,
        )

        deployment_traffic_change.additional_properties = d
        return deployment_traffic_change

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
