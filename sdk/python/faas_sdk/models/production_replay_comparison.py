from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.production_replay_comparison_status import (
    ProductionReplayComparisonStatus,
    check_production_replay_comparison_status,
)

if TYPE_CHECKING:
    from ..models.production_replay import ProductionReplay


T = TypeVar("T", bound="ProductionReplayComparison")


@_attrs_define
class ProductionReplayComparison:
    """The baseline and candidate replay results for a retained production request."""

    comparison_id: UUID
    app: str
    promotion_attempt_id: str
    status: ProductionReplayComparisonStatus
    fixture_sha256: str
    baseline: ProductionReplay
    """The recorded result of replaying a production request in isolation."""
    candidate: ProductionReplay
    """The recorded result of replaying a production request in isolation."""
    release_diff_path: str
    release_diff_command: str
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        comparison_id = str(self.comparison_id)

        app = self.app

        promotion_attempt_id = self.promotion_attempt_id

        status: str = self.status

        fixture_sha256 = self.fixture_sha256

        baseline = self.baseline.to_dict()

        candidate = self.candidate.to_dict()

        release_diff_path = self.release_diff_path

        release_diff_command = self.release_diff_command

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "comparison_id": comparison_id,
                "app": app,
                "promotion_attempt_id": promotion_attempt_id,
                "status": status,
                "fixture_sha256": fixture_sha256,
                "baseline": baseline,
                "candidate": candidate,
                "release_diff_path": release_diff_path,
                "release_diff_command": release_diff_command,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.production_replay import ProductionReplay

        d = dict(src_dict)
        comparison_id = UUID(d.pop("comparison_id"))

        app = d.pop("app")

        promotion_attempt_id = d.pop("promotion_attempt_id")

        status = check_production_replay_comparison_status(d.pop("status"))

        fixture_sha256 = d.pop("fixture_sha256")

        baseline = ProductionReplay.from_dict(d.pop("baseline"))

        candidate = ProductionReplay.from_dict(d.pop("candidate"))

        release_diff_path = d.pop("release_diff_path")

        release_diff_command = d.pop("release_diff_command")

        production_replay_comparison = cls(
            comparison_id=comparison_id,
            app=app,
            promotion_attempt_id=promotion_attempt_id,
            status=status,
            fixture_sha256=fixture_sha256,
            baseline=baseline,
            candidate=candidate,
            release_diff_path=release_diff_path,
            release_diff_command=release_diff_command,
        )

        production_replay_comparison.additional_properties = d
        return production_replay_comparison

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
