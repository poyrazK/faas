from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_git_hub_production_smoke_status import (
    ReleaseGitHubProductionSmokeStatus,
    check_release_git_hub_production_smoke_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_git_hub_production_smoke_attempt import ReleaseGitHubProductionSmokeAttempt


T = TypeVar("T", bound="ReleaseGitHubProductionSmoke")


@_attrs_define
class ReleaseGitHubProductionSmoke:
    """GitHub Actions smoke-check evidence for the promoted release."""

    status: ReleaseGitHubProductionSmokeStatus
    attempts: list[ReleaseGitHubProductionSmokeAttempt] | Unset = UNSET
    """Recent GitHub job attempts with the newest first."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        attempts: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.attempts, Unset):
            attempts = []
            for attempts_item_data in self.attempts:
                attempts_item = attempts_item_data.to_dict()
                attempts.append(attempts_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
            }
        )
        if attempts is not UNSET:
            field_dict["attempts"] = attempts

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_git_hub_production_smoke_attempt import ReleaseGitHubProductionSmokeAttempt

        d = dict(src_dict)
        status = check_release_git_hub_production_smoke_status(d.pop("status"))

        _attempts = d.pop("attempts", UNSET)
        attempts: list[ReleaseGitHubProductionSmokeAttempt] | Unset = UNSET
        if _attempts is not UNSET:
            attempts = []
            for attempts_item_data in _attempts:
                attempts_item = ReleaseGitHubProductionSmokeAttempt.from_dict(attempts_item_data)

                attempts.append(attempts_item)

        release_git_hub_production_smoke = cls(
            status=status,
            attempts=attempts,
        )

        release_git_hub_production_smoke.additional_properties = d
        return release_git_hub_production_smoke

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
