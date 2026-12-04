from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..models.app_health_next_action_kind import AppHealthNextActionKind, check_app_health_next_action_kind
from ..types import UNSET, Unset

T = TypeVar("T", bound="AppHealthNextAction")


@_attrs_define
class AppHealthNextAction:
    """Exact evidence target for a read-only follow-up. Request selectors require debugger access."""

    kind: AppHealthNextActionKind
    deployment_id: str
    request_id: str | Unset = UNSET
    """Retained telemetry row ID for request evidence."""

    def to_dict(self) -> dict[str, Any]:
        kind: str = self.kind

        deployment_id = self.deployment_id

        request_id = self.request_id

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "kind": kind,
                "deployment_id": deployment_id,
            }
        )
        if request_id is not UNSET:
            field_dict["request_id"] = request_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        kind = check_app_health_next_action_kind(d.pop("kind"))

        deployment_id = d.pop("deployment_id")

        request_id = d.pop("request_id", UNSET)

        app_health_next_action = cls(
            kind=kind,
            deployment_id=deployment_id,
            request_id=request_id,
        )

        return app_health_next_action
