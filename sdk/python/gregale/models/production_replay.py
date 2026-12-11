from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.production_replay_kind import ProductionReplayKind, check_production_replay_kind
from ..models.production_replay_method import ProductionReplayMethod, check_production_replay_method
from ..models.production_replay_status import ProductionReplayStatus, check_production_replay_status
from ..types import UNSET, Unset

T = TypeVar("T", bound="ProductionReplay")


@_attrs_define
class ProductionReplay:
    """The recorded result of replaying a production request in isolation."""

    replay_id: UUID
    kind: ProductionReplayKind
    app: str
    promotion_attempt_id: str
    deployment_id: UUID
    """Original retained release."""
    artifact_pin: str
    method: ProductionReplayMethod
    path: str
    status: ProductionReplayStatus
    isolated_deployment_id: UUID | Unset = UNSET
    """Isolated copy that answered the GET."""
    http_status: int | Unset = UNSET
    checked_at: datetime.datetime | Unset = UNSET
    blocker: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        replay_id = str(self.replay_id)

        kind: str = self.kind

        app = self.app

        promotion_attempt_id = self.promotion_attempt_id

        deployment_id = str(self.deployment_id)

        artifact_pin = self.artifact_pin

        method: str = self.method

        path = self.path

        status: str = self.status

        isolated_deployment_id: str | Unset = UNSET
        if not isinstance(self.isolated_deployment_id, Unset):
            isolated_deployment_id = str(self.isolated_deployment_id)

        http_status = self.http_status

        checked_at: str | Unset = UNSET
        if not isinstance(self.checked_at, Unset):
            checked_at = self.checked_at.isoformat()

        blocker = self.blocker

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "replay_id": replay_id,
                "kind": kind,
                "app": app,
                "promotion_attempt_id": promotion_attempt_id,
                "deployment_id": deployment_id,
                "artifact_pin": artifact_pin,
                "method": method,
                "path": path,
                "status": status,
            }
        )
        if isolated_deployment_id is not UNSET:
            field_dict["isolated_deployment_id"] = isolated_deployment_id
        if http_status is not UNSET:
            field_dict["http_status"] = http_status
        if checked_at is not UNSET:
            field_dict["checked_at"] = checked_at
        if blocker is not UNSET:
            field_dict["blocker"] = blocker

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        replay_id = UUID(d.pop("replay_id"))

        kind = check_production_replay_kind(d.pop("kind"))

        app = d.pop("app")

        promotion_attempt_id = d.pop("promotion_attempt_id")

        deployment_id = UUID(d.pop("deployment_id"))

        artifact_pin = d.pop("artifact_pin")

        method = check_production_replay_method(d.pop("method"))

        path = d.pop("path")

        status = check_production_replay_status(d.pop("status"))

        _isolated_deployment_id = d.pop("isolated_deployment_id", UNSET)
        isolated_deployment_id: UUID | Unset
        if isinstance(_isolated_deployment_id, Unset):
            isolated_deployment_id = UNSET
        else:
            isolated_deployment_id = UUID(_isolated_deployment_id)

        http_status = d.pop("http_status", UNSET)

        _checked_at = d.pop("checked_at", UNSET)
        checked_at: datetime.datetime | Unset
        if isinstance(_checked_at, Unset):
            checked_at = UNSET
        else:
            checked_at = datetime.datetime.fromisoformat(_checked_at)

        blocker = d.pop("blocker", UNSET)

        production_replay = cls(
            replay_id=replay_id,
            kind=kind,
            app=app,
            promotion_attempt_id=promotion_attempt_id,
            deployment_id=deployment_id,
            artifact_pin=artifact_pin,
            method=method,
            path=path,
            status=status,
            isolated_deployment_id=isolated_deployment_id,
            http_status=http_status,
            checked_at=checked_at,
            blocker=blocker,
        )

        production_replay.additional_properties = d
        return production_replay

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
