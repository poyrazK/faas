from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_event_handler_check_status import (
    ReleaseEventHandlerCheckStatus,
    check_release_event_handler_check_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_event_handler_result import ReleaseEventHandlerResult
    from ..models.release_event_handler_subscriber import ReleaseEventHandlerSubscriber


T = TypeVar("T", bound="ReleaseEventHandlerCheck")


@_attrs_define
class ReleaseEventHandlerCheck:
    """Status and results of a contained handler check for a release candidate."""

    deployment_id: UUID
    fixtures_sha256: str
    status: ReleaseEventHandlerCheckStatus
    fixtures: list[ReleaseEventHandlerResult]
    subscriber: ReleaseEventHandlerSubscriber | Unset = UNSET
    """The subscriber app and release exercised by a handler-hop fixture."""
    artifact_sha256: str | Unset = UNSET
    code: str | Unset = UNSET
    started_at: datetime.datetime | Unset = UNSET
    deadline_at: datetime.datetime | Unset = UNSET
    finished_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = str(self.deployment_id)

        fixtures_sha256 = self.fixtures_sha256

        status: str = self.status

        fixtures = []
        for fixtures_item_data in self.fixtures:
            fixtures_item = fixtures_item_data.to_dict()
            fixtures.append(fixtures_item)

        subscriber: dict[str, Any] | Unset = UNSET
        if not isinstance(self.subscriber, Unset):
            subscriber = self.subscriber.to_dict()

        artifact_sha256 = self.artifact_sha256

        code = self.code

        started_at: str | Unset = UNSET
        if not isinstance(self.started_at, Unset):
            started_at = self.started_at.isoformat()

        deadline_at: str | Unset = UNSET
        if not isinstance(self.deadline_at, Unset):
            deadline_at = self.deadline_at.isoformat()

        finished_at: str | Unset = UNSET
        if not isinstance(self.finished_at, Unset):
            finished_at = self.finished_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
                "fixtures_sha256": fixtures_sha256,
                "status": status,
                "fixtures": fixtures,
            }
        )
        if subscriber is not UNSET:
            field_dict["subscriber"] = subscriber
        if artifact_sha256 is not UNSET:
            field_dict["artifact_sha256"] = artifact_sha256
        if code is not UNSET:
            field_dict["code"] = code
        if started_at is not UNSET:
            field_dict["started_at"] = started_at
        if deadline_at is not UNSET:
            field_dict["deadline_at"] = deadline_at
        if finished_at is not UNSET:
            field_dict["finished_at"] = finished_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_handler_result import ReleaseEventHandlerResult
        from ..models.release_event_handler_subscriber import ReleaseEventHandlerSubscriber

        d = dict(src_dict)
        deployment_id = UUID(d.pop("deployment_id"))

        fixtures_sha256 = d.pop("fixtures_sha256")

        status = check_release_event_handler_check_status(d.pop("status"))

        fixtures = []
        _fixtures = d.pop("fixtures")
        for fixtures_item_data in _fixtures:
            fixtures_item = ReleaseEventHandlerResult.from_dict(fixtures_item_data)

            fixtures.append(fixtures_item)

        _subscriber = d.pop("subscriber", UNSET)
        subscriber: ReleaseEventHandlerSubscriber | Unset
        if isinstance(_subscriber, Unset):
            subscriber = UNSET
        else:
            subscriber = ReleaseEventHandlerSubscriber.from_dict(_subscriber)

        artifact_sha256 = d.pop("artifact_sha256", UNSET)

        code = d.pop("code", UNSET)

        _started_at = d.pop("started_at", UNSET)
        started_at: datetime.datetime | Unset
        if isinstance(_started_at, Unset):
            started_at = UNSET
        else:
            started_at = datetime.datetime.fromisoformat(_started_at)

        _deadline_at = d.pop("deadline_at", UNSET)
        deadline_at: datetime.datetime | Unset
        if isinstance(_deadline_at, Unset):
            deadline_at = UNSET
        else:
            deadline_at = datetime.datetime.fromisoformat(_deadline_at)

        _finished_at = d.pop("finished_at", UNSET)
        finished_at: datetime.datetime | Unset
        if isinstance(_finished_at, Unset):
            finished_at = UNSET
        else:
            finished_at = datetime.datetime.fromisoformat(_finished_at)

        release_event_handler_check = cls(
            deployment_id=deployment_id,
            fixtures_sha256=fixtures_sha256,
            status=status,
            fixtures=fixtures,
            subscriber=subscriber,
            artifact_sha256=artifact_sha256,
            code=code,
            started_at=started_at,
            deadline_at=deadline_at,
            finished_at=finished_at,
        )

        release_event_handler_check.additional_properties = d
        return release_event_handler_check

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
