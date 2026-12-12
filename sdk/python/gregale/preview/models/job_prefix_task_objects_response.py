from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.job_prefix_task_object import JobPrefixTaskObject


T = TypeVar("T", bound="JobPrefixTaskObjectsResponse")


@_attrs_define
class JobPrefixTaskObjectsResponse:
    """A prefix run task's objects, in key order, with where to reach them."""

    run_id: UUID
    task_index: int
    bucket: str
    prefix: str
    endpoint: str
    region: str
    objects: list[JobPrefixTaskObject]
    output_prefix: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        run_id = str(self.run_id)

        task_index = self.task_index

        bucket = self.bucket

        prefix = self.prefix

        endpoint = self.endpoint

        region = self.region

        objects = []
        for objects_item_data in self.objects:
            objects_item = objects_item_data.to_dict()
            objects.append(objects_item)

        output_prefix = self.output_prefix

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "run_id": run_id,
                "task_index": task_index,
                "bucket": bucket,
                "prefix": prefix,
                "endpoint": endpoint,
                "region": region,
                "objects": objects,
            }
        )
        if output_prefix is not UNSET:
            field_dict["output_prefix"] = output_prefix

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.job_prefix_task_object import JobPrefixTaskObject

        d = dict(src_dict)
        run_id = UUID(d.pop("run_id"))

        task_index = d.pop("task_index")

        bucket = d.pop("bucket")

        prefix = d.pop("prefix")

        endpoint = d.pop("endpoint")

        region = d.pop("region")

        objects = []
        _objects = d.pop("objects")
        for objects_item_data in _objects:
            objects_item = JobPrefixTaskObject.from_dict(objects_item_data)

            objects.append(objects_item)

        output_prefix = d.pop("output_prefix", UNSET)

        job_prefix_task_objects_response = cls(
            run_id=run_id,
            task_index=task_index,
            bucket=bucket,
            prefix=prefix,
            endpoint=endpoint,
            region=region,
            objects=objects,
            output_prefix=output_prefix,
        )

        job_prefix_task_objects_response.additional_properties = d
        return job_prefix_task_objects_response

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
