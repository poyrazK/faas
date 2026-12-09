from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.production_replay_comparison import ProductionReplayComparison
    from ..models.production_replay_repair_fixture import ProductionReplayRepairFixture


T = TypeVar("T", bound="ProductionReplayRepair")


@_attrs_define
class ProductionReplayRepair:
    """A repair review associated with a production replay comparison."""

    comparison: ProductionReplayComparison
    """The baseline and candidate replay results for a retained production request."""
    app_id: UUID
    repository: str
    """GitHub owner and repository pinned by the replayed release."""
    commit_sha: str
    source_root: str
    fixture: ProductionReplayRepairFixture | Unset = UNSET
    """Retained synthetic fixture when requested."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        comparison = self.comparison.to_dict()

        app_id = str(self.app_id)

        repository = self.repository

        commit_sha = self.commit_sha

        source_root = self.source_root

        fixture: dict[str, Any] | Unset = UNSET
        if not isinstance(self.fixture, Unset):
            fixture = self.fixture.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "comparison": comparison,
                "app_id": app_id,
                "repository": repository,
                "commit_sha": commit_sha,
                "source_root": source_root,
            }
        )
        if fixture is not UNSET:
            field_dict["fixture"] = fixture

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.production_replay_comparison import ProductionReplayComparison
        from ..models.production_replay_repair_fixture import ProductionReplayRepairFixture

        d = dict(src_dict)
        comparison = ProductionReplayComparison.from_dict(d.pop("comparison"))

        app_id = UUID(d.pop("app_id"))

        repository = d.pop("repository")

        commit_sha = d.pop("commit_sha")

        source_root = d.pop("source_root")

        _fixture = d.pop("fixture", UNSET)
        fixture: ProductionReplayRepairFixture | Unset
        if isinstance(_fixture, Unset):
            fixture = UNSET
        else:
            fixture = ProductionReplayRepairFixture.from_dict(_fixture)

        production_replay_repair = cls(
            comparison=comparison,
            app_id=app_id,
            repository=repository,
            commit_sha=commit_sha,
            source_root=source_root,
            fixture=fixture,
        )

        production_replay_repair.additional_properties = d
        return production_replay_repair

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
