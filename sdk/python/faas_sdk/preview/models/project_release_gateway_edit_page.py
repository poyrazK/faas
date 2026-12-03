from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_release_gateway_edit_page_coverage import (
    ProjectReleaseGatewayEditPageCoverage,
    check_project_release_gateway_edit_page_coverage,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_release_gateway_edit import ProjectReleaseGatewayEdit
    from ..models.project_release_gateway_edit_batch import (
        ProjectReleaseGatewayEditBatch,
    )


T = TypeVar("T", bound="ProjectReleaseGatewayEditPage")


@_attrs_define
class ProjectReleaseGatewayEditPage:
    """Retained edits to app-owned gateway rules for authorized workloads in the selected environment at the time of the
    edit.

    """

    coverage: ProjectReleaseGatewayEditPageCoverage
    items: list[ProjectReleaseGatewayEdit]
    next_before: str | Unset = UNSET
    """ Pass as gateway_before for the next page with the same selected activation pair. """
    retention_cutoff: datetime.datetime | Unset = UNSET
    """ The start of the expected retention window when the baseline is older. Earlier rows may have been pruned.
    """
    policy_batches: list[ProjectReleaseGatewayEditBatch] | Unset = UNSET
    """ Redacted net changes for committed rule-set versions referenced by edits on this page. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        coverage: str = self.coverage

        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        next_before = self.next_before

        retention_cutoff: str | Unset = UNSET
        if not isinstance(self.retention_cutoff, Unset):
            retention_cutoff = self.retention_cutoff.isoformat()

        policy_batches: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.policy_batches, Unset):
            policy_batches = []
            for policy_batches_item_data in self.policy_batches:
                policy_batches_item = policy_batches_item_data.to_dict()
                policy_batches.append(policy_batches_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "coverage": coverage,
                "items": items,
            }
        )
        if next_before is not UNSET:
            field_dict["next_before"] = next_before
        if retention_cutoff is not UNSET:
            field_dict["retention_cutoff"] = retention_cutoff
        if policy_batches is not UNSET:
            field_dict["policy_batches"] = policy_batches

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_release_gateway_edit import ProjectReleaseGatewayEdit
        from ..models.project_release_gateway_edit_batch import (
            ProjectReleaseGatewayEditBatch,
        )

        d = dict(src_dict)
        coverage = check_project_release_gateway_edit_page_coverage(d.pop("coverage"))

        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ProjectReleaseGatewayEdit.from_dict(items_item_data)

            items.append(items_item)

        next_before = d.pop("next_before", UNSET)

        _retention_cutoff = d.pop("retention_cutoff", UNSET)
        retention_cutoff: datetime.datetime | Unset
        if isinstance(_retention_cutoff, Unset):
            retention_cutoff = UNSET
        else:
            retention_cutoff = datetime.datetime.fromisoformat(_retention_cutoff)

        _policy_batches = d.pop("policy_batches", UNSET)
        policy_batches: list[ProjectReleaseGatewayEditBatch] | Unset = UNSET
        if _policy_batches is not UNSET:
            policy_batches = []
            for policy_batches_item_data in _policy_batches:
                policy_batches_item = ProjectReleaseGatewayEditBatch.from_dict(
                    policy_batches_item_data
                )

                policy_batches.append(policy_batches_item)

        project_release_gateway_edit_page = cls(
            coverage=coverage,
            items=items,
            next_before=next_before,
            retention_cutoff=retention_cutoff,
            policy_batches=policy_batches,
        )

        project_release_gateway_edit_page.additional_properties = d
        return project_release_gateway_edit_page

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
