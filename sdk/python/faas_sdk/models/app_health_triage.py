from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..models.app_health_triage_code import AppHealthTriageCode, check_app_health_triage_code
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.app_health_next_action import AppHealthNextAction


T = TypeVar("T", bound="AppHealthTriage")


@_attrs_define
class AppHealthTriage:
    """Primary finding from the current assessment, with an exact evidence target when available."""

    code: AppHealthTriageCode
    summary: str
    observed_at: datetime.datetime | Unset = UNSET
    next_: AppHealthNextAction | Unset = UNSET
    """Exact evidence target for a read-only follow-up. Request selectors require debugger access."""

    def to_dict(self) -> dict[str, Any]:
        code: str = self.code

        summary = self.summary

        observed_at: str | Unset = UNSET
        if not isinstance(self.observed_at, Unset):
            observed_at = self.observed_at.isoformat()

        next_: dict[str, Any] | Unset = UNSET
        if not isinstance(self.next_, Unset):
            next_ = self.next_.to_dict()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "code": code,
                "summary": summary,
            }
        )
        if observed_at is not UNSET:
            field_dict["observed_at"] = observed_at
        if next_ is not UNSET:
            field_dict["next"] = next_

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.app_health_next_action import AppHealthNextAction

        d = dict(src_dict)
        code = check_app_health_triage_code(d.pop("code"))

        summary = d.pop("summary")

        _observed_at = d.pop("observed_at", UNSET)
        observed_at: datetime.datetime | Unset
        if isinstance(_observed_at, Unset):
            observed_at = UNSET
        else:
            observed_at = datetime.datetime.fromisoformat(_observed_at)

        _next_ = d.pop("next", UNSET)
        next_: AppHealthNextAction | Unset
        if isinstance(_next_, Unset):
            next_ = UNSET
        else:
            next_ = AppHealthNextAction.from_dict(_next_)

        app_health_triage = cls(
            code=code,
            summary=summary,
            observed_at=observed_at,
            next_=next_,
        )

        return app_health_triage
