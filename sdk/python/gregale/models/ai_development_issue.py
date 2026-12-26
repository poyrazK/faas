from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define

from ..models.ai_development_issue_environment import (
    AIDevelopmentIssueEnvironment,
    check_ai_development_issue_environment,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="AIDevelopmentIssue")


@_attrs_define
class AIDevelopmentIssue:
    """Request to issue a scoped AI development credential."""

    name: str
    integration_id: UUID
    environment: AIDevelopmentIssueEnvironment
    expires_in_hours: int
    budget_millicents: int
    models: list[str]
    approve_preview: bool | Unset = False

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        integration_id = str(self.integration_id)

        environment: str = self.environment

        expires_in_hours = self.expires_in_hours

        budget_millicents = self.budget_millicents

        models = self.models

        approve_preview = self.approve_preview

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "name": name,
                "integration_id": integration_id,
                "environment": environment,
                "expires_in_hours": expires_in_hours,
                "budget_millicents": budget_millicents,
                "models": models,
            }
        )
        if approve_preview is not UNSET:
            field_dict["approve_preview"] = approve_preview

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        name = d.pop("name")

        integration_id = UUID(d.pop("integration_id"))

        environment = check_ai_development_issue_environment(d.pop("environment"))

        expires_in_hours = d.pop("expires_in_hours")

        budget_millicents = d.pop("budget_millicents")

        models = cast(list[str], d.pop("models"))

        approve_preview = d.pop("approve_preview", UNSET)

        ai_development_issue = cls(
            name=name,
            integration_id=integration_id,
            environment=environment,
            expires_in_hours=expires_in_hours,
            budget_millicents=budget_millicents,
            models=models,
            approve_preview=approve_preview,
        )

        return ai_development_issue
