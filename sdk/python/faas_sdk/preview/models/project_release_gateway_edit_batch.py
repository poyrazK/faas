from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_diff_route_policy import ReleaseDiffRoutePolicy


T = TypeVar("T", bound="ProjectReleaseGatewayEditBatch")


@_attrs_define
class ProjectReleaseGatewayEditBatch:
    """One app's net gateway policy change in a committed transaction. Diff coverage reflects availability of the exact
    linked versions.

    """

    id: str
    app_id: UUID
    after_version: int
    diff: ReleaseDiffRoutePolicy
    """ A redacted comparison of the app-owned gateway rules captured for the selected deployments. """
    before_version: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        app_id = str(self.app_id)

        after_version = self.after_version

        diff = self.diff.to_dict()

        before_version = self.before_version

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "app_id": app_id,
                "after_version": after_version,
                "diff": diff,
            }
        )
        if before_version is not UNSET:
            field_dict["before_version"] = before_version

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_route_policy import ReleaseDiffRoutePolicy

        d = dict(src_dict)
        id = d.pop("id")

        app_id = UUID(d.pop("app_id"))

        after_version = d.pop("after_version")

        diff = ReleaseDiffRoutePolicy.from_dict(d.pop("diff"))

        before_version = d.pop("before_version", UNSET)

        project_release_gateway_edit_batch = cls(
            id=id,
            app_id=app_id,
            after_version=after_version,
            diff=diff,
            before_version=before_version,
        )

        project_release_gateway_edit_batch.additional_properties = d
        return project_release_gateway_edit_batch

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
