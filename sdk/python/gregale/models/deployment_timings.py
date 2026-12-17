from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="DeploymentTimings")


@_attrs_define
class DeploymentTimings:
    """Recorded wall-clock intervals in milliseconds. Intervals can overlap. Unavailable or unfinished intervals are
    omitted.

    """

    build_queue_ms: int | Unset = UNSET
    """Build enqueue to worker start."""
    build_execution_ms: int | Unset = UNSET
    """Worker start to build finish, including cache lookup."""
    post_build_image_ms: int | Unset = UNSET
    """Successful worker finish to the end of the enclosing image_build stage, including handoff time."""
    hosting_verification_ms: int | Unset = UNSET
    """Hosting verification start to completion, including retries. Can overlap snapshot preparation."""
    time_to_ready_ms: int | Unset = UNSET
    """Deployment creation to the first successfully completed readiness stage. Excludes client upload time."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        build_queue_ms = self.build_queue_ms

        build_execution_ms = self.build_execution_ms

        post_build_image_ms = self.post_build_image_ms

        hosting_verification_ms = self.hosting_verification_ms

        time_to_ready_ms = self.time_to_ready_ms

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if build_queue_ms is not UNSET:
            field_dict["build_queue_ms"] = build_queue_ms
        if build_execution_ms is not UNSET:
            field_dict["build_execution_ms"] = build_execution_ms
        if post_build_image_ms is not UNSET:
            field_dict["post_build_image_ms"] = post_build_image_ms
        if hosting_verification_ms is not UNSET:
            field_dict["hosting_verification_ms"] = hosting_verification_ms
        if time_to_ready_ms is not UNSET:
            field_dict["time_to_ready_ms"] = time_to_ready_ms

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        build_queue_ms = d.pop("build_queue_ms", UNSET)

        build_execution_ms = d.pop("build_execution_ms", UNSET)

        post_build_image_ms = d.pop("post_build_image_ms", UNSET)

        hosting_verification_ms = d.pop("hosting_verification_ms", UNSET)

        time_to_ready_ms = d.pop("time_to_ready_ms", UNSET)

        deployment_timings = cls(
            build_queue_ms=build_queue_ms,
            build_execution_ms=build_execution_ms,
            post_build_image_ms=post_build_image_ms,
            hosting_verification_ms=hosting_verification_ms,
            time_to_ready_ms=time_to_ready_ms,
        )

        deployment_timings.additional_properties = d
        return deployment_timings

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
