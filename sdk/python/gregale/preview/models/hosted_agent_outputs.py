from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.hosted_agent_outputs_deliveries_item import HostedAgentOutputsDeliveriesItem
    from ..models.hosted_agent_outputs_files_item import HostedAgentOutputsFilesItem


T = TypeVar("T", bound="HostedAgentOutputs")


@_attrs_define
class HostedAgentOutputs:
    """The result, files and log tail of a finished hosted run."""

    log_tail: str
    log_truncated: bool
    files: list[HostedAgentOutputsFilesItem]
    partial: bool | Unset = UNSET
    """True when the run did not succeed: the result and files are what it left behind and may be incomplete. They
    are never delivered."""
    result: Any | Unset = UNSET
    deliveries: list[HostedAgentOutputsDeliveriesItem] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        log_tail = self.log_tail

        log_truncated = self.log_truncated

        files = []
        for files_item_data in self.files:
            files_item = files_item_data.to_dict()
            files.append(files_item)

        partial = self.partial

        result = self.result

        deliveries: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.deliveries, Unset):
            deliveries = []
            for deliveries_item_data in self.deliveries:
                deliveries_item = deliveries_item_data.to_dict()
                deliveries.append(deliveries_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "log_tail": log_tail,
                "log_truncated": log_truncated,
                "files": files,
            }
        )
        if partial is not UNSET:
            field_dict["partial"] = partial
        if result is not UNSET:
            field_dict["result"] = result
        if deliveries is not UNSET:
            field_dict["deliveries"] = deliveries

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.hosted_agent_outputs_deliveries_item import HostedAgentOutputsDeliveriesItem
        from ..models.hosted_agent_outputs_files_item import HostedAgentOutputsFilesItem

        d = dict(src_dict)
        log_tail = d.pop("log_tail")

        log_truncated = d.pop("log_truncated")

        files = []
        _files = d.pop("files")
        for files_item_data in _files:
            files_item = HostedAgentOutputsFilesItem.from_dict(files_item_data)

            files.append(files_item)

        partial = d.pop("partial", UNSET)

        result = d.pop("result", UNSET)

        _deliveries = d.pop("deliveries", UNSET)
        deliveries: list[HostedAgentOutputsDeliveriesItem] | Unset = UNSET
        if _deliveries is not UNSET:
            deliveries = []
            for deliveries_item_data in _deliveries:
                deliveries_item = HostedAgentOutputsDeliveriesItem.from_dict(deliveries_item_data)

                deliveries.append(deliveries_item)

        hosted_agent_outputs = cls(
            log_tail=log_tail,
            log_truncated=log_truncated,
            files=files,
            partial=partial,
            result=result,
            deliveries=deliveries,
        )

        hosted_agent_outputs.additional_properties = d
        return hosted_agent_outputs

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
